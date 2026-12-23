package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// An extension's set is the one its Set names, and "dax/" and its name
// with version "1" when it names none.
func TestSetIDNamesTheSetAnExtensionNamesOrItsOwn(t *testing.T) {
	for _, tc := range []struct {
		ext                 extension.Extension
		wantID, wantVersion string
	}{
		{extension.Extension{Name: "dax-coding", Set: extension.ToolSet{ID: toolset.StandardID, Version: toolset.StandardVersion}}, toolset.StandardID, toolset.StandardVersion},
		{extension.Extension{Name: "dax-a2a"}, "dax/dax-a2a", "1"},
		{extension.Extension{Name: "dax-box", Set: extension.ToolSet{ID: "workspace-mcp/fetch", Version: "1"}}, "workspace-mcp/fetch", "1"},
	} {
		if got := setID(tc.ext); got != tc.wantID {
			t.Errorf("setID(%s) = %q, want %q", tc.ext.Name, got, tc.wantID)
		}
		if got := setVersionOf(tc.ext); got != tc.wantVersion {
			t.Errorf("setVersionOf(%s) = %q, want %q", tc.ext.Name, got, tc.wantVersion)
		}
	}
}

// TestToolSetsBuildTheirToolsOverTheLibrarysEnv checks the adapter: each
// extension with Tools is a set of its name, built at the read limit and
// with the task setting the library's environment gives, and over the
// session's own files; an extension without Tools is no set.
func TestToolSetsBuildTheirToolsOverTheLibrarysEnv(t *testing.T) {
	files := tool.NewFiles(localWorkspace(t, t.TempDir()))
	var got []extension.ToolEnv
	record := func(te extension.ToolEnv) []agenttool.Tool {
		got = append(got, te)
		return nil
	}
	exts := []extension.Extension{
		{Name: "dax-coding", Set: extension.ToolSet{ID: toolset.StandardID, Version: toolset.StandardVersion}, Tools: record, ReadOnly: []string{"read"}},
		{Name: "dax-a2a"},
		{Name: "program", Tools: record},
	}
	builders, err := toolSets(func(int64) ([]extension.Extension, error) { return exts, nil }, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(builders) != 2 {
		t.Fatalf("got %d builders, want 2: only the extensions with Tools", len(builders))
	}
	for _, tc := range []struct {
		name        string
		builder     int
		env         toolset.Env
		wantID      string
		wantVersion string
		readOnly    []string
	}{
		{"coding, in process", 0, toolset.Env{MaxReadBytes: 1024}, toolset.StandardID, toolset.StandardVersion, []string{"read"}},
		{"program, served", 1, toolset.Env{Served: true, NoTasks: true, MaxReadBytes: 2048}, "dax/program", "1", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got = nil
			set, err := builders[tc.builder](tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if set.ID != tc.wantID || set.Version != tc.wantVersion {
				t.Errorf("set = %q %q, want %q %q", set.ID, set.Version, tc.wantID, tc.wantVersion)
			}
			if !slices.Equal(set.ReadOnly, tc.readOnly) {
				t.Errorf("read-only = %v, want %v", set.ReadOnly, tc.readOnly)
			}
			if len(got) != 1 {
				t.Fatalf("Tools called %d times, want once", len(got))
			}
			te := got[0]
			if te.Files != files || te.MaxReadBytes != tc.env.MaxReadBytes || te.NoTasks != tc.env.NoTasks {
				t.Errorf("ToolEnv = %+v, want the session's files and the library's environment %+v", te, tc.env)
			}
		})
	}
}

// TestServedSetsBuildAtTheSessionsLimit checks that a served session's
// extensions are built at the read limit its environment names, and that
// a builder whose extension the session does not have fails.
func TestServedSetsBuildAtTheSessionsLimit(t *testing.T) {
	var limits []int64
	exts := func(maxRead int64) ([]extension.Extension, error) {
		limits = append(limits, maxRead)
		return []extension.Extension{{Name: "program", Tools: func(extension.ToolEnv) []agenttool.Tool { return nil }}}, nil
	}
	builders, err := ServedSets(exts, tool.NewFiles(localWorkspace(t, t.TempDir())))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := builders[0](toolset.Env{MaxReadBytes: 4096, Served: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(limits, int64(4096)) {
		t.Errorf("extensions built at %v, want the session's limit 4096 among them", limits)
	}
	gone := func(maxRead int64) ([]extension.Extension, error) {
		if maxRead == 4096 {
			return nil, errors.New("no extensions")
		}
		return []extension.Extension{{Name: "program", Tools: func(extension.ToolEnv) []agenttool.Tool { return nil }}}, nil
	}
	builders, err = ServedSets(gone, tool.NewFiles(localWorkspace(t, t.TempDir())))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := builders[0](toolset.Env{MaxReadBytes: 4096}); err == nil {
		t.Error("a builder whose session's extensions fail gave a set")
	}
}

// Two extensions of one name fail the sets before any set is built,
// whether or not both have tools: a set is named for its extension.
func TestTwoExtensionsOfOneNameFailTheSets(t *testing.T) {
	rec := func(extension.ToolEnv) []agenttool.Tool { return nil }
	for _, tc := range []struct {
		name string
		exts []extension.Extension
		want string // "" when the sets build
	}{
		{"two with tools", []extension.Extension{{Name: "program", Tools: rec}, {Name: "program", Tools: rec}}, "two extensions named program"},
		{"one with tools, one without", []extension.Extension{{Name: "program", Tools: rec}, {Name: "program"}}, "two extensions named program"},
		{"distinct names", []extension.Extension{{Name: "a", Tools: rec}, {Name: "b", Tools: rec}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list := func(int64) ([]extension.Extension, error) { return tc.exts, nil }
			_, err := ServedSets(list, tool.NewFiles(localWorkspace(t, t.TempDir())))
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("err = %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// With no files, a served set's tools act over the environment's workspace:
// the box's relay builds the sets over a throwaway one to read their
// definitions, and the place's offering serves them over its own.
func TestServedSetsWithNoFilesActOverTheEnvWorkspace(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	var got *tool.Files
	exts := func(int64) ([]extension.Extension, error) {
		return []extension.Extension{{Name: "program", Tools: func(te extension.ToolEnv) []agenttool.Tool {
			got = te.Files
			return nil
		}}}, nil
	}
	builders, err := ServedSets(exts, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws := localWorkspace(t, dir)
	if _, err := builders[0](toolset.Env{Workspace: ws, MaxReadBytes: 1024, Served: true}); err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("the set's tools got no Files")
	}
	if got.Workspace() != ws {
		t.Errorf("the tools' Files is over %v, want the environment's workspace", got.Workspace())
	}
	b, err := got.ReadFile("a.txt", 1024)
	if err != nil || string(b) != "hello" {
		t.Errorf("ReadFile = %q, %v; want hello", b, err)
	}
}

// stoppable is a task that counts its cancels.
type stoppable struct {
	jobTask
	cancels *int
}

func (s stoppable) Cancel(context.Context) error { *s.cancels++; return nil }

// Every set dax serves (dax execute's and workspace-mcp's too) stops the
// task of a call its caller gave up on, and leaves one its caller takes.
func TestServedSetsStopTheTaskOfAnAbandonedCall(t *testing.T) {
	for _, tc := range []struct {
		name    string
		gaveUp  bool
		cancels int
	}{
		{"the caller gave up", true, 1},
		{"the caller takes it", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cancels := 0
			start := agenttool.NewFunc("start", "Start.", nil, func(context.Context, agenttool.Call) (agenttool.Result, error) {
				if tc.gaveUp {
					cancel()
				}
				res := agenttool.Text("started")
				res.Task = stoppable{jobTask{id: "a", done: make(chan struct{})}, &cancels}
				return res, nil
			})
			builders, err := ServedSets(func(int64) ([]extension.Extension, error) {
				return []extension.Extension{{Name: "program", Tools: func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{start} }}}, nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			set, err := builders[0](toolset.Env{Workspace: localWorkspace(t, t.TempDir()), Served: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := set.Tools[0].Execute(ctx, agenttool.Call{ID: "c", Args: []byte(`{}`)}); err != nil {
				t.Fatal(err)
			}
			if cancels != tc.cancels {
				t.Errorf("the task was cancelled %d times, want %d", cancels, tc.cancels)
			}
		})
	}
}
