package boxplace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/language"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// checkMaker is placeMaker that can run plans and name trees, as the place
// maker can: a run passes, and names the tree the place has now; a return
// carries the tree the place has then.
type checkMaker struct {
	*placeMaker
	out string

	mu   sync.Mutex
	tree string
	ran  []agentworkspace.Plan
}

func (c *checkMaker) setTree(t string) {
	c.mu.Lock()
	c.tree = t
	c.mu.Unlock()
}

func (c *checkMaker) Run(_ context.Context, _ string, plan agentworkspace.Plan) (agentworkspace.RunResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ran = append(c.ran, plan)
	file := filepath.Join(c.out, "run-0.out")
	if err := os.WriteFile(file, []byte("ok\n"), 0o600); err != nil {
		return agentworkspace.RunResult{}, err
	}
	return agentworkspace.RunResult{
		Run:   agentworkspace.StepResult{Ran: true, Commands: []agentworkspace.CommandResult{{Output: file, Ran: true, Bytes: 3}}},
		Trees: []agentworkspace.RepoTree{{Path: ".", Tree: c.tree}},
		Dir:   c.out,
	}, nil
}

func (c *checkMaker) Tree(context.Context, string) ([]agentworkspace.RepoTree, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return []agentworkspace.RepoTree{{Path: ".", Tree: c.tree}}, nil
}

func (c *checkMaker) KeptRuns() int { return 8 }

func (c *checkMaker) Return(_ context.Context, _ string) (agentworkspace.Returned, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return agentworkspace.Returned{Repos: []agentworkspace.ReturnedRepo{{Path: ".", Branch: "dax/x", Head: "abcdef0123456789", Commits: 1, Tree: c.tree}}}, nil
}

func goTestCheck() boxconfig.Check {
	return boxconfig.Check{
		Description:  "the project's tests",
		Plan:         boxconfig.Plan{Run: []boxconfig.PlanCommand{{Argv: []string{"go", "test", "./..."}, Dir: "sub", Env: map[string]string{"CGO_ENABLED": "0"}}}, Restore: []string{"**/*_test.go"}, TimeoutSeconds: 60},
		RefuseWrites: true,
	}
}

// The checks of a resolved box are the box server's, field for field.
func TestBoxChecksAreTheConfigsPlans(t *testing.T) {
	c := goTestCheck()
	c.Plan.Baseline = &boxconfig.Baseline{Build: []boxconfig.PlanCommand{{Argv: []string{"go", "mod", "download"}}}}
	c.Plan.Build = []boxconfig.PlanCommand{{Argv: []string{"go", "build", "./..."}}}
	c.Plan.Remove = []string{"**/vendor/**"}
	got := boxChecks(map[string]boxconfig.Check{"test": c})["test"]
	if got.Description != c.Description || !got.RefuseWrites {
		t.Errorf("check %+v", got)
	}
	p := got.Plan
	if p.Run[0].Argv[2] != "./..." || p.Run[0].Dir != "sub" || p.Run[0].Env["CGO_ENABLED"] != "0" || p.Build[0].Argv[1] != "build" ||
		p.Baseline == nil || p.Baseline.Build[0].Argv[2] != "download" || p.Restore[0] != "**/*_test.go" || p.Remove[0] != "**/vendor/**" || p.TimeoutSeconds != 60 {
		t.Errorf("plan %+v", p)
	}
	if boxChecks(nil) != nil {
		t.Error("no checks is nil")
	}
	// What this package converts passes the library's own checks.
	if err := box.CheckChecks(boxChecks(map[string]boxconfig.Check{"test": c})); err != nil {
		t.Errorf("the library refuses a check the config accepts: %v", err)
	}
}

// A check of the host config reaches the model through the box server: the
// tool descriptions and the place statement name it and its description, a
// run is the maker's, and a return says whether the tree it carried is the tree
// the check ran on, in words Summary shows the person.
func TestChecksReachTheModelAndTheReturnSaysTheirState(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changed bool
		want    string
	}{
		{"the tree is the run's", false, "check test: passed (run 1) on the tree returned"},
		{"the work changed after the run", true, "check test: passed (run 1), but the tree returned is not the tree it ran on: the work changed after it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cm := &checkMaker{placeMaker: newPlaceMaker(t), out: t.TempDir(), tree: "tree-1"}
			o := Options{Mode: agentworkspace.ModeClone, Host: boxconfig.HostConfig{Checks: map[string]boxconfig.Check{"test": goTestCheck()}, CheckClipBytes: 1024}}
			var said []string
			o.Say = func(s string) { said = append(said, s) }
			bo := serverOptions(cm, agentworkspace.MakeRequest{Location: cm.dir}, o,
				ServerSettings{Name: "dax", Version: "test", Sets: []toolset.Builder{toolset.Standard()}})
			bo.Dial = cm.dial
			if len(bo.Checks) != 1 || bo.ClipBytes != 1024 || bo.OnError == nil {
				t.Fatalf("options: %d checks, clip %d, OnError %v", len(bo.Checks), bo.ClipBytes, bo.OnError != nil)
			}
			srv, err := box.NewServer(bo)
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			st, ct := sdk.NewInMemoryTransports()
			if _, err := srv.Connect(ctx, st); err != nil {
				t.Fatal(err)
			}
			r, err := connect.Connect(ctx, ct, connect.ConnectOptions{Name: "harness", Version: "test"})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			l := NewLifecycle(r)
			if _, _, err := l.Make(ctx, agentworkspace.ModeClone, false); err != nil {
				t.Fatalf("Make: %v", err)
			}

			// The place statement names the check and its description.
			place, err := r.Place(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var notes []string
			for _, n := range place.Notes {
				notes = append(notes, n.Text)
			}
			if all := strings.Join(notes, "\n"); !strings.Contains(all, "check test: the project's tests") {
				t.Errorf("the place statement's notes %q do not name the check and its description", notes)
			}
			// The tools are the check set's, and their descriptions list the checks.
			sets := map[string]bool{}
			for _, s := range r.Sets() {
				sets[s.ID] = true
			}
			if !sets["workspace-mcp/check"] {
				t.Fatalf("the offering does not serve the check set: %v", sets)
			}
			list, err := r.Tools(ctx)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(list)
			for _, want := range []string{`\"check_status\"`, `- test: the project's tests`} {
				if !strings.Contains(string(raw), strings.ReplaceAll(want, `\"`, `"`)) && !strings.Contains(string(raw), want) {
					t.Errorf("the tool list does not hold %q", want)
				}
			}

			// A run is the maker's, from the config's plan.
			res, err := r.Call(agenttool.ContextWithTasks(ctx, nil), connect.Call{Tool: "check", Call: agenttool.Call{ID: "c1", Args: json.RawMessage(`{"name":"test"}`)}})
			if err != nil {
				t.Fatal(err)
			}
			if text := res.Output.String(); !strings.Contains(text, "passed") {
				t.Errorf("check result %q", text)
			}
			cm.mu.Lock()
			ran := len(cm.ran)
			cm.mu.Unlock()
			if ran != 1 {
				t.Fatalf("the maker ran %d plans", ran)
			}
			if tc.changed {
				cm.setTree("tree-2")
			}
			ret, err := l.Return(ctx)
			if err != nil {
				t.Fatalf("Return: %v", err)
			}
			if sum := Summary(ret); !strings.Contains(sum, tc.want) {
				t.Errorf("the summary %q does not say %q", sum, tc.want)
			}
		})
	}
}

// What a return says of a check that was never run, one that failed and one
// whose tree it cannot compare, and of heads no check covers.
func TestCheckLines(t *testing.T) {
	cs := []returnedCheck{
		{Check: "lint", State: "none", TreeIsRun: "unknown"},
		{Check: "test", State: "failed", LastRun: 2, TreeIsRun: "true"},
		{Check: "vet", State: "passed", LastRun: 3, TreeIsRun: "unknown", Note: "carried, not covered by the check", Unnamed: []struct {
			Path string   `json:"path"`
			Refs []string `json:"refs"`
		}{{Path: "sub\x1b[2J", Refs: []string{"refs/x"}}}},
	}
	got := strings.Join(checkLines(cs), "\n")
	for _, want := range []string{
		"check lint: not run, so the returned work is not verified by it",
		"check test: failed (run 2) on the tree returned",
		"check vet: passed (run 3); whether the tree returned is the tree it ran on is not known",
		"carried but not covered by any check: sub [2J",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lines %q lack %q", got, want)
		}
	}
	if strings.ContainsRune(got, 0x1b) {
		t.Errorf("a control character reached the lines: %q", got)
	}
	more := strings.Join(checkLines([]returnedCheck{
		{Check: "go-test", State: "passed", LastRun: 2, TreeIsRun: "true", Manifests: []string{"go.mod", "go.sum"}},
		{Check: "go-vet", State: "missing", TreeIsRun: "unknown"},
	}), "\n")
	for _, want := range []string{"check go-test: passed (run 2) on the tree returned; go.mod, go.sum changed since the session started, so a pass may rest on that", "check go-vet: missing: it existed when the place was made, but its project marker is gone"} {
		if !strings.Contains(more, want) {
			t.Errorf("lines %q lack %q", more, want)
		}
	}
	if checkLines(nil) != nil {
		t.Error("no checks, no lines")
	}
}

// A box's language servers are the profile's list over the host's, resolved by
// the library (all is every shipped one), and reach the box server's options; a
// name the library has no server for is refused naming the profile.
func TestBoxLanguageServers(t *testing.T) {
	h := boxconfig.HostConfig{LanguageServers: []string{"go"}, LanguageServersMax: 2}
	r, err := h.Resolve(boxconfig.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if names, err := LanguageServers(r); err != nil || strings.Join(names, ",") != "go" {
		t.Errorf("LanguageServers = %v, %v", names, err)
	}
	o := Options{Host: h}
	got := serverOptions(fakeServerMaker{}, agentworkspace.MakeRequest{Location: "/home/me/app"}, o, ServerSettings{Name: "dax", Version: "v1"})
	if strings.Join(got.Language.Servers, ",") != "go" || got.Language.Max != 2 {
		t.Errorf("Language = %+v", got.Language)
	}
	all, _ := boxconfig.HostConfig{LanguageServers: []string{"all"}}.Resolve(boxconfig.Request{})
	if names, err := LanguageServers(all); err != nil || len(names) < 2 {
		t.Errorf("all = %v, %v", names, err)
	}
	bad, _ := boxconfig.HostConfig{LanguageServers: []string{"cobol"}}.Resolve(boxconfig.Request{})
	if _, err := LanguageServers(bad); err == nil || !strings.Contains(err.Error(), `profile "default"`) || !strings.Contains(err.Error(), "cobol") {
		t.Errorf("an unshipped ecosystem: %v", err)
	}
	none := serverOptions(fakeServerMaker{}, agentworkspace.MakeRequest{Location: "/home/me/app"}, Options{}, ServerSettings{Name: "dax"})
	if len(none.Language.Servers) != 0 {
		t.Errorf("no config, Language = %+v", none.Language)
	}
}

// The command the box runs the place's program by carries the language servers the
// box host config names, put after serve by the box server (Options.Language), and a
// place of a box with none gets none.
func TestTheOfferingIsStartedWithTheLanguageServers(t *testing.T) {
	for _, tc := range []struct {
		name string
		host boxconfig.HostConfig
		want []string
	}{
		{"servers and a cap", boxconfig.HostConfig{LanguageServers: []string{"go"}, LanguageServersMax: 2}, []string{"--language-servers", "go", "--language-servers-max", "2"}},
		{"none", boxconfig.HostConfig{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			p := newPlaceMaker(t)
			bo := serverOptions(p, agentworkspace.MakeRequest{Location: p.dir}, Options{Mode: agentworkspace.ModeClone, Host: tc.host},
				ServerSettings{Name: "dax", Version: "test", Sets: []toolset.Builder{toolset.Standard()}})
			bo.Dial = p.dial
			srv, err := box.NewServer(bo)
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			st, ct := sdk.NewInMemoryTransports()
			if _, err := srv.Connect(ctx, st); err != nil {
				t.Fatal(err)
			}
			r, err := connect.Connect(ctx, ct, connect.ConnectOptions{Name: "harness", Version: "test"})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if _, _, err := NewLifecycle(r).Make(ctx, agentworkspace.ModeClone, false); err != nil {
				t.Fatalf("Make: %v", err)
			}
			argv := p.lastArgv()
			at := slices.Index(argv, "serve")
			if at < 0 {
				t.Fatalf("the place's program was run as %q", argv)
			}
			got := argv[at+1:]
			if len(tc.want) == 0 {
				if slices.Contains(argv, "--language-servers") {
					t.Errorf("a box with no language servers runs %q", argv)
				}
				return
			}
			if len(got) < len(tc.want) || !slices.Equal(got[:len(tc.want)], tc.want) {
				t.Errorf("the place's program is run as %q; want %q right after serve", argv, tc.want)
			}
		})
	}
}

// A box asked for language servers makes its place when the place's program
// serves the language set (the box holds the relay to the sets it knows, so dax
// must hand it that set), and when the program serves none the make still
// succeeds, with a note and no language tools.
func TestABoxWithLanguageServersMakesItsPlace(t *testing.T) {
	prov, err := language.New(language.Options{Enabled: []string{"go"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		more  []toolset.Builder
		offer bool
		note  string
	}{
		{"the place serves them", []toolset.Builder{prov.Builder()}, true, ""},
		{"the place's program is older", nil, true, "language servers are configured but not offered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			p := newPlaceMakerWith(t, tc.more...)
			o := Options{Mode: agentworkspace.ModeClone, Host: boxconfig.HostConfig{LanguageServers: []string{"go"}}}
			bo := serverOptions(p, agentworkspace.MakeRequest{Location: p.dir}, o,
				ServerSettings{Name: "dax", Version: "test", Sets: []toolset.Builder{toolset.Standard()}})
			bo.Dial = p.dial
			srv, err := box.NewServer(bo)
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			st, ct := sdk.NewInMemoryTransports()
			if _, err := srv.Connect(ctx, st); err != nil {
				t.Fatal(err)
			}
			r, err := connect.Connect(ctx, ct, connect.ConnectOptions{Name: "harness", Version: "test"})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if _, _, err := NewLifecycle(r).Make(ctx, agentworkspace.ModeClone, false); err != nil {
				t.Fatalf("Make: %v", err)
			}
			offered := false
			for _, s := range r.Sets() {
				offered = offered || s.ID == "workspace-mcp/language"
			}
			// The box lists the set either way; with an older program its tools
			// answer that they are not available, and the statement says so.
			if offered != tc.offer {
				t.Errorf("the language set is listed: %v, want %v", offered, tc.offer)
			}
			place, err := r.Place(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var notes []string
			for _, n := range place.Notes {
				notes = append(notes, n.Text)
			}
			if got := strings.Contains(strings.Join(notes, "\n"), "language servers are configured but not offered"); got != (tc.note != "") {
				t.Errorf("notes %q: the not-offered note is %v, want %v", notes, got, tc.note != "")
			}
		})
	}
}

// The box derives checks from the project with no config, a name with no shipped checks
// is refused naming the profile, and a configured check replaces a derived one of its
// name through the box's own options.
func TestEcosystemChecksReachTheBox(t *testing.T) {
	r, _ := boxconfig.HostConfig{}.Resolve(boxconfig.Request{})
	if names, err := EcosystemChecks(r); err != nil || len(names) != 1 || names[0] != "all" {
		t.Errorf("default %v, %v", names, err)
	}
	got := serverOptions(fakeServerMaker{}, agentworkspace.MakeRequest{Location: "/home/me/app"}, Options{}, ServerSettings{Name: "dax"})
	if len(got.EcosystemChecks.Enabled) != 1 || got.EcosystemChecks.Enabled[0] != "all" {
		t.Errorf("options %+v", got.EcosystemChecks)
	}
	off := serverOptions(fakeServerMaker{}, agentworkspace.MakeRequest{Location: "/home/me/app"}, Options{Host: boxconfig.HostConfig{EcosystemChecks: boxconfig.NewEcosystemChecks("off")}}, ServerSettings{Name: "dax"})
	if len(off.EcosystemChecks.Enabled) != 0 {
		t.Errorf("off: %+v", off.EcosystemChecks)
	}
	bad, _ := boxconfig.HostConfig{EcosystemChecks: boxconfig.NewEcosystemChecks("cobol")}.Resolve(boxconfig.Request{})
	if _, err := EcosystemChecks(bad); err == nil || !strings.Contains(err.Error(), "cobol") {
		t.Errorf("an unshipped ecosystem: %v", err)
	}
}

// project_file reaches the box's options: on by default, off when the config says so,
// the profile over the host; services given by images alone start no service from a
// config file of ours (the project's file names it).
func TestProjectFileReachesTheBox(t *testing.T) {
	req := agentworkspace.MakeRequest{Location: "/home/me/app"}
	for _, c := range []struct {
		name string
		host boxconfig.HostConfig
		off  bool
	}{
		{"default", boxconfig.HostConfig{}, false},
		{"host off", boxconfig.HostConfig{ProjectFile: "off"}, true},
		{"host off, profile on", boxconfig.HostConfig{ProjectFile: "off", DefaultProfile: "p", Units: map[string]boxconfig.Unit{"workspace": {}}, Profiles: map[string]boxconfig.Profile{"p": {Workspace: "workspace", ProjectFile: "on"}}}, false},
	} {
		got := serverOptions(fakeServerMaker{}, req, Options{Host: c.host}, ServerSettings{Name: "dax"})
		if got.ProjectFileOff != c.off {
			t.Errorf("%s: ProjectFileOff %v, want %v", c.name, got.ProjectFileOff, c.off)
		}
	}
	img := boxconfig.HostConfig{Services: &boxconfig.Services{Images: []string{"postgres:*"}}}
	got := serverOptions(fakeServerMaker{}, req, Options{Host: img}, ServerSettings{Name: "dax"})
	if got.Services.Read != nil || len(got.Services.Caps.Images) != 1 {
		t.Errorf("images only: %+v", got.Services)
	}
	if got.Services.Project == nil {
		t.Errorf("images only, project_file on: no project reader")
	}
	// project_file off: no project reader.
	img.ProjectFile = "off"
	if got := serverOptions(fakeServerMaker{}, req, Options{Host: img}, ServerSettings{Name: "dax"}); got.Services.Project != nil {
		t.Errorf("project_file off: project reader set")
	}
	// A host file: both are passed; the library decides which wins.
	img.ProjectFile = ""
	img.Services.File = "/etc/dax/compose.yaml"
	if got := serverOptions(fakeServerMaker{}, req, Options{Host: img}, ServerSettings{Name: "dax"}); got.Services.Read == nil || got.Services.Project == nil {
		t.Errorf("host file and project_file on: %+v", got.Services)
	}
}
