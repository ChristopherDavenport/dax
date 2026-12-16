package dax

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
)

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
		{name: "down asks on a terminal", args: []string{"down"}, tty: true, in: "abandon\n", out: []string{"return/abandon"}, calls: []string{"abandon " + persistentID}},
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
		{name: "proxy takes no name", args: []string{"proxy", "x"}, err: "unexpected argument"},
		{name: "egress with no arguments asks for its rules", args: []string{"egress"}, err: "--rules is required"},
		{name: "no verb", out: []string{"dax box [command]"}},
		{name: "another verb", args: []string{"rm"}, err: `unknown command "rm" for "dax box"`},
		{name: "proxy's -check, as an older box host sends it", args: []string{"proxy", "-check", "127.0.0.1:1"}, err: "-check: flags take two dashes now: --check; a box runs the dax of the box host that made it"},
		{name: "pull is withdrawn", args: []string{"pull"}, err: "pull is withdrawn"},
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
