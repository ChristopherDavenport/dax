package dax

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
)

// runBoxCmd runs args in dax's command tree with dax box acting through
// d, its input in (nil: standard input) and its output out.
func runBoxCmd(ctx context.Context, args []string, p program, d boxDeps, in io.Reader, out io.Writer) error {
	root := newRootCmd(p)
	if old, _, err := root.Find([]string{"box"}); err == nil && old != root {
		root.RemoveCommand(old)
	}
	root.AddCommand(newBoxCmd(p, d))
	if in != nil {
		root.SetIn(in)
	}
	root.SetOut(out)
	return execute(ctx, root, args)
}

func TestBoxRefusalsOnTheCommandLine(t *testing.T) {
	h := home(t)
	t.Chdir(t.TempDir())
	cfg := filepath.Join(h, "executor.json")
	if err := os.WriteFile(cfg, []byte(`{"executor":{"command":"ssh host dax execute"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p := program{name: "dax", version: "test"}
	for _, tc := range []struct {
		args  []string
		wants string
	}{
		{[]string{"--box", "--executor", "ssh host dax execute"}, "give --box=false to use this executor"},
		{[]string{"--box", "--config", cfg}, `give --executor "" to run them in a box`},
		{[]string{"--box-host", "ssh://build"}, "--box-host goes with --box"},
		{[]string{"--box-profile", "go"}, "--box-profile goes with --box"},
		{[]string{"--box", "--box-host", "build"}, "box.host"},
		{[]string{"--box", "--box-profile", "--privileged"}, "--box-profile"},
		{[]string{"--box-internet", "on"}, "--box-internet goes with --box"},
		{[]string{"--box", "--box-internet", "sideways"}, "want off, on or allow"},
		{[]string{"sessions", "list", "--box", "--executor", "ssh host dax execute"}, "give --box=false"},
	} {
		err := run(context.Background(), sessionArgs(tc.args), p)
		if err == nil || !strings.Contains(err.Error(), tc.wants) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.wants)
		}
	}
}

// fakeMaker records what dax box asks of the place maker.
type fakeMaker struct {
	calls []string
	fail  error
}

func (m *fakeMaker) Status(_ context.Context, id string) (workspace.PlaceStatus, error) {
	m.calls = append(m.calls, "status "+id)
	return workspace.PlaceStatus{Repos: []workspace.RepoStatus{{Path: "app", Branch: "main", Head: "0123456789abcdef", Dirty: 2, Ahead: 1}}}, m.fail
}

func (m *fakeMaker) Discards(_ context.Context, id string) (workspace.DiscardList, error) {
	m.calls = append(m.calls, "discards "+id)
	return workspace.DiscardList{Total: 3, Bytes: 42}, nil
}

func (m *fakeMaker) Return(_ context.Context, id string) (workspace.Returned, error) {
	m.calls = append(m.calls, "return "+id)
	return workspace.Returned{Notes: []string{"landed"}}, m.fail
}

func (m *fakeMaker) Abandon(_ context.Context, id string) (workspace.Returned, error) {
	m.calls = append(m.calls, "abandon "+id)
	return workspace.Returned{}, m.fail
}

const (
	persistentID = "0000000000aa"
	sessionID    = "0000000000bb"
	elsewhereID  = "0000000000cc"
	endedID      = "0000000000dd"
	heldID       = "0000000000ee"
)

// placeState writes a place maker's state directory: a persistent place and a
// session's place over project, a place over another directory, and an ended
// one. held also gets a persistent place over project that is held.
func placeState(t *testing.T, project string, held bool) string {
	t.Helper()
	state := t.TempDir()
	put := func(id string, m checkout.Manifest) {
		m.ID, m.Version = id, 1
		dir := filepath.Join(state, id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := checkout.WriteManifest(dir, m); err != nil {
			t.Fatal(err)
		}
		lock, err := checkout.LockDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if id == heldID {
			t.Cleanup(func() { _ = lock.Unlock() })
		} else if err := lock.Unlock(); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-3 * time.Hour)
		if err := os.Chtimes(filepath.Join(dir, "lock"), old, old); err != nil {
			t.Fatal(err)
		}
	}
	put(persistentID, checkout.Manifest{Location: project, Made: true, Persistent: true, Runtime: "runsc"})
	put(sessionID, checkout.Manifest{Location: project, Made: true, Mode: "rw", Runtime: "runc"})
	put(elsewhereID, checkout.Manifest{Location: "/elsewhere", Made: true, Persistent: true})
	put(endedID, checkout.Manifest{Location: project, Made: true, Persistent: true, Ended: true})
	if held {
		put(heldID, checkout.Manifest{Location: project, Made: true, Persistent: true})
	}
	return state
}

func TestBoxCommand(t *testing.T) {
	home(t)
	dir := t.TempDir()
	t.Chdir(dir)
	_, project, err := projectPlace(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := program{name: "dax", version: "test"}
	for _, tc := range []struct {
		name  string
		args  []string
		held  bool
		tty   bool
		in    string
		fail  error
		out   []string // in what it prints, its spaces made one
		not   string   // not in it
		err   string
		calls []string
	}{
		{
			name: "ls lists every place",
			args: []string{"ls"},
			held: true,
			out: []string{
				"ID LOCATION MODE RUNTIME PERSISTENT HELD AGE STATE",
				persistentID + " " + project + " clone runsc yes no 3h made",
				sessionID + " " + project + " rw runc no no 3h made",
				elsewhereID + " /elsewhere clone yes no 3h made",
				heldID + " " + project + " clone yes yes 3h made",
				"yes no 3h ended",
			},
		},
		{
			name:  "status is this directory's places, and the work in those not held",
			args:  []string{"status"},
			held:  true,
			out:   []string{persistentID + ": app on main at 0123456789ab, 2 changed, 1 commits ahead", persistentID + ": a return drops 3 files", heldID + ": a running session holds it"},
			not:   elsewhereID,
			calls: []string{"status " + persistentID, "discards " + persistentID, "status " + sessionID, "discards " + sessionID},
		},
		{name: "status says what the maker cannot read", args: []string{"status"}, fail: errors.New("its container is stopped"), out: []string{persistentID + ": its container is stopped"}, calls: []string{"status " + persistentID, "status " + sessionID}},
		{name: "down --return", args: []string{"down", "--return"}, out: []string{"place " + persistentID + " returned:", "landed"}, calls: []string{"return " + persistentID}},
		{name: "down --abandon", args: []string{"down", "--abandon"}, out: []string{"place " + persistentID + " abandoned:"}, calls: []string{"abandon " + persistentID}},
		{name: "down asks on a terminal, naming the project and the mode", args: []string{"down"}, tty: true, in: "abandon\n", out: []string{"place " + persistentID + " over " + project + " (mode clone): return its work, or abandon it? [return/abandon]"}, calls: []string{"abandon " + persistentID}},
		{name: "status's help", args: []string{"status", "--help"}, out: []string{"told it is busy", "up to a minute"}},
		{name: "ls's help", args: []string{"ls", "--help"}, out: []string{"told it is busy", "whichever program made it (workspace-mcp's box among them)"}},
		{name: "down's help", args: []string{"down", "--help"}, out: []string{"told it is busy", "whichever program made it (workspace-mcp's box among them)"}},
		{name: "down takes no other answer", args: []string{"down"}, tty: true, in: "y\n", err: "say which"},
		{name: "down takes no empty answer", args: []string{"down"}, tty: true, err: "say which"},
		{name: "down refuses without a terminal", args: []string{"down"}, err: "say which"},
		{name: "down not both", args: []string{"down", "--return", "--abandon"}, err: "--return"},
		{name: "down by ID", args: []string{"down", "--abandon", elsewhereID}, calls: []string{"abandon " + elsewhereID}},
		{name: "down of no such place", args: []string{"down", "--abandon", "nginx"}, err: `no place "nginx"`},
		{name: "down of a held place", args: []string{"down", "--return", heldID}, held: true, err: "a running session holds place " + heldID},
		{name: "down with several names them", args: []string{"down", "--return"}, held: true, err: "several persistent places"},
		{name: "down that fails", args: []string{"down", "--return"}, fail: errors.New("no room"), err: "place " + persistentID + ": no room", calls: []string{"return " + persistentID}},
		{name: "up is gone", args: []string{"up"}, err: "dax box up is gone: run `dax --box`"},
		{name: "up's old flags get the same answer", args: []string{"up", "--profile", "go"}, err: "dax box up is gone"},
		{name: "serve is gone with the box host", args: []string{"serve"}, err: "dax box serve is gone with the box host: run `dax --box`"},
		{name: "serve's old flags get the same answer", args: []string{"serve", "--project", "/src/app", "-config", "x"}, err: "dax box serve is gone"},
		{name: "pull is gone with the box host", args: []string{"pull"}, err: "dax box pull is gone with the box host: run `dax --box`"},
		{name: "pull's old flags get the same answer", args: []string{"pull", "--branch", "b", "--force"}, err: "dax box pull is gone"},
		{name: "proxy is gone with the box host", args: []string{"proxy"}, err: "dax box proxy is gone with the box host"},
		{name: "proxy's old flags get the same answer", args: []string{"proxy", "--check", "127.0.0.1:3128"}, err: "dax box proxy is gone"},
		{name: "egress with no arguments asks for its rules", args: []string{"egress"}, err: "--rules is required"},
		{name: "no verb", out: []string{"dax box [command]"}, not: "gone"},
		{name: "another verb", args: []string{"rm"}, err: `unknown command "rm" for "dax box"`},
		{name: "status takes no name", args: []string{"status", "x"}, err: "unexpected argument"},
		{name: "ls takes no name", args: []string{"ls", "x"}, err: "unexpected argument"},
		{name: "down takes one ID", args: []string{"down", "a", "b"}, err: `unexpected argument "b"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := placeState(t, project, tc.held)
			m := &fakeMaker{fail: tc.fail}
			d := boxDeps{
				maker:    func() (placeMaker, error) { return m, nil },
				stateDir: func() string { return state },
				terminal: func() bool { return tc.tty },
			}
			var out bytes.Buffer
			err := runBoxCmd(context.Background(), append([]string{"box"}, tc.args...), p, d, strings.NewReader(tc.in), &out)
			if !slices.Equal(m.calls, tc.calls) {
				t.Errorf("maker calls = %q, want %q", m.calls, tc.calls)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(strings.Fields(out.String()), " ")
			for _, want := range tc.out {
				if !strings.Contains(got, want) {
					t.Errorf("printed %q, want %q in it", got, want)
				}
			}
			if tc.not != "" && strings.Contains(got, tc.not) {
				t.Errorf("printed %q, want no %q in it", got, tc.not)
			}
		})
	}
}

// A place whose record is damaged is listed as unreadable, and down ends
// neither it nor anything else; an ID that is a path names no place.
func TestBoxDownRefusesADamagedPlaceAndAPath(t *testing.T) {
	home(t)
	dir := t.TempDir()
	t.Chdir(dir)
	_, project, err := projectPlace(dir)
	if err != nil {
		t.Fatal(err)
	}
	state := placeState(t, project, false)
	damaged := filepath.Join(state, persistentID)
	entries, err := os.ReadDir(damaged)
	if err != nil {
		t.Fatal(err)
	}
	// Every file of the record but its lock, whatever the maker names them.
	for _, e := range entries {
		if e.Name() != "lock" {
			write(t, filepath.Join(damaged, e.Name()), "{damaged")
		}
	}
	// A directory beside the state directory that a path as an ID would
	// reach.
	beside := filepath.Join(filepath.Dir(state), "beside")
	write(t, filepath.Join(beside, "kept"), "kept")
	files := func() []string {
		t.Helper()
		var out []string
		for _, root := range []string{state, beside} {
			err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
				if err != nil || e.IsDir() {
					return err
				}
				data, err := os.ReadFile(path)
				out = append(out, path+" "+string(data))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	before := files()

	m := &fakeMaker{}
	d := boxDeps{
		maker:    func() (placeMaker, error) { return m, nil },
		stateDir: func() string { return state },
		terminal: func() bool { return true },
	}
	dax := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runBoxCmd(context.Background(), append([]string{"box"}, args...), program{name: "dax", version: "test"}, d, strings.NewReader("abandon\n"), &out)
		return strings.Join(strings.Fields(out.String()), " "), err
	}
	out, err := dax("ls")
	if err != nil || !strings.Contains(out, persistentID+" ") || !strings.Contains(out, " unreadable") {
		t.Errorf("ls printed %q (%v), want the damaged place listed as unreadable", out, err)
	}
	for _, tc := range []struct {
		args []string
		err  string
	}{
		{[]string{"down", persistentID}, "its record cannot be read"},
		{[]string{"down", "--return", persistentID}, "its record cannot be read"},
		{[]string{"down", "--abandon", persistentID}, "its record cannot be read"},
		{[]string{"down", "--abandon", "../beside"}, `no place "../beside"`},
		{[]string{"down", "--abandon", "../" + filepath.Base(state) + "/" + sessionID}, "no place"},
		{[]string{"down", "--abandon", beside}, "no place"},
		{[]string{"down", "--abandon", filepath.Join(state, sessionID)}, "no place"},
	} {
		out, err := dax(tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.err)
		}
		if strings.Contains(out, "return/abandon") {
			t.Errorf("%v: it asked: %q", tc.args, out)
		}
	}
	// The refusal says where the place's work may be, and how to find what
	// to remove.
	_, err = dax("down", persistentID)
	for _, want := range []string{"Work not yet returned may be in its directory, " + damaged + ".", "by hand", "docker ps -a --filter label=agentworkspace.checkout=" + persistentID} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("down: err = %v, want %q", err, want)
		}
	}
	if len(m.calls) != 0 {
		t.Errorf("the maker was asked %q, want nothing", m.calls)
	}
	if after := files(); !slices.Equal(after, before) {
		t.Errorf("the files changed from %q to %q", before, after)
	}
}

// A box host config a box could rewrite, or that another could, refuses the
// session that asks for a box.
func TestABoxSessionRefusesAHostConfigItCannotTrust(t *testing.T) {
	home(t)
	dir := t.TempDir()
	inProject := filepath.Join(dir, "box-host.json")
	write(t, inProject, `{}`)
	writable := filepath.Join(t.TempDir(), "box-host.json")
	write(t, writable, `{"units":{"workspace":{},"s":{"image":"node:24","command":["x"],"allow":["a.test"],"secrets":{"T":"env:T"}}},"profiles":{"default":{"workspace":"workspace","mcp":["s"]}}}`)
	// Past the umask.
	if err := os.Chmod(writable, 0o666); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, path, refused string }{
		{"a config in the project", inProject, "lies in the project"},
		{"a config others can write", writable, "writable by group or others"},
	} {
		if _, err := loadProjectHostConfig(tc.path, dir); err == nil || !strings.Contains(err.Error(), tc.refused) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.refused)
		}
	}
}
