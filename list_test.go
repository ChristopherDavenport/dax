package dax

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	dbox "github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// listRig records sessions into one store, on this machine and through
// the test binary run as `dax execute` (TestMain), and lists them as
// dax sessions list does.
type listRig struct {
	t    *testing.T
	root string
}

// record starts a session and closes it, which leaves its header in
// the store, and returns its ID. With argv it runs through an executor
// started by argv over box; the test binary takes no arguments as an
// executor, so argv's words past the first only make another address
// to the same box.
func (r listRig) record(dir string, argv []string, box string) string {
	return r.recordNamed(dir, argv, box, "")
}

// recordNamed is record, and the session is named (/name) first when
// name is not empty.
func (r listRig) recordNamed(dir string, argv []string, box, name string) string {
	t := r.t
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	o := agent.Options{Streamer: &echo.Adapter{}, Model: "echo", Dir: dir, Root: r.root, UserDir: t.TempDir()}
	if argv != nil {
		t.Setenv(executeRoot, box)
		ex, err := agent.DialExecutor(ctx, argv, agent.ExecutorOptions{Name: "dax", Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		defer ex.Close()
		o.Executor = ex
		// The session takes the extensions the executor serves.
		o.Extensions = []extension.Extension{coding.New(0), stray}
	}
	s, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if name != "" {
		if err := s.SetName(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	id := s.ID()
	s.Close()
	// Two sessions a moment apart have distinct created_at, which
	// orders them.
	time.Sleep(5 * time.Millisecond)
	return id
}

// list is what dax sessions list prints from dir with the user's file at cfg ("" for
// none) and the --executor flag, nil when not given: the IDs, and the
// lines.
func (r listRig) list(dir, cfg string, flag *string) ([]string, string) {
	t := r.t
	t.Helper()
	var out bytes.Buffer
	if err := runList(context.Background(), &out, r.root, dir, cfg, config.Flags{Executor: flag}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if f := strings.Fields(line); len(f) > 2 {
			ids = append(ids, f[2])
		}
	}
	slices.Sort(ids)
	return ids, out.String()
}

// dax sessions list lists the project here: with no executor, the sessions whose
// tools acted in this directory, and with one configured, by the
// --executor flag or the user's file in either of its forms, the
// project of the workspace the latest session reached at that address
// recorded, whichever address reached its other sessions. It dials
// nothing: an address no session used lists nothing.
func TestListFindsTheProjectWhereTheToolsActed(t *testing.T) {
	h := home(t)
	r := listRig{t: t, root: filepath.Join(t.TempDir(), "sessions")}
	here, box, box2 := t.TempDir(), t.TempDir(), t.TempDir()
	bin := os.Args[0]
	a, a2, d := []string{bin, "addr-a"}, []string{bin, "addr-a2"}, []string{bin, "addr-d"}

	local := r.record(here, nil, "")
	// Through an executor whose root is this directory's path: not a
	// session of this machine's directory.
	sameRoot := r.record(here, []string{bin, "addr-c"}, here)
	inBox := r.record(here, a, box)
	otherAddr := r.record(t.TempDir(), a2, box)
	// addr-d led to box, then to box2: box2 is its project now.
	dOld := r.record(here, d, box)
	dNew := r.record(here, d, box2)

	// Sessions recorded before dax wrote the workspace: one here, which
	// is listed here as before, and one whose cwd is the box's root,
	// which no executor finds.
	st, err := cas.Open(r.root)
	if err != nil {
		t.Fatal(err)
	}
	var old []string
	for _, cwd := range []string{here, box} {
		s, err := st.Create(context.Background(), agentsession.Header{CWD: cwd})
		if err != nil {
			t.Fatal(err)
		}
		old = append(old, s.Header().ID)
	}
	// A --box session over here: its place records the project's box name
	// as its ref, and its cwd is the box's root.
	projHere, err := dbox.ProjectDir(here)
	if err != nil {
		t.Fatal(err)
	}
	placeWS := json.RawMessage(`{"kind":"container","ref":"` + dbox.NameFor(projHere) + `","root":"/work","instance":"abc"}`)
	ps, err := st.Create(context.Background(), agentsession.Header{CWD: "/work", Extra: map[string]json.RawMessage{"dax:workspace": placeWS}})
	if err != nil {
		t.Fatal(err)
	}
	placed := ps.Header().ID
	st.Close()
	oldHere, oldBox := old[0], old[1]
	placedAt := "  container " + dbox.NameFor(projHere) + ":/work"

	sorted := func(ids ...string) []string { slices.Sort(ids); return ids }
	boxSessions := sorted(inBox, otherAddr, dOld)
	quoted := func(argv []string) string {
		var b strings.Builder
		for i, w := range argv {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString("'" + w + "'")
		}
		return b.String()
	}
	userFile := func(name string, executor any) string {
		data, err := json.Marshal(map[string]any{"executor": executor})
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(h, name)
		write(t, p, string(data))
		return p
	}
	mark := filepath.Join(t.TempDir(), "dialed")
	for _, tc := range []struct {
		name string
		cfg  string
		flag *string
		want []string
		at   string // what each line ends with
	}{
		{"no executor", "", nil, sorted(local, oldHere, placed), ""},
		{"--executor", "", str(quoted(a)), boxSessions, "  container box:" + box},
		{"--executor at another address to the box", "", str(quoted(a2)), boxSessions, "  container box:" + box},
		{"the config's command as a string", userFile("string.json", map[string]any{"command": quoted(a)}), nil, boxSessions, "  container box:" + box},
		{"the config's command as an array", userFile("array.json", map[string]any{"command": a}), nil, boxSessions, "  container box:" + box},
		{"--executor \"\" clears the config's", userFile("cleared.json", map[string]any{"command": a}), str(""), sorted(local, oldHere, placed), ""},
		{"the latest session at an address decides", "", str(quoted(d)), []string{dNew}, "  container box:" + box2},
		{"an executor whose root is this path", "", str(quoted([]string{bin, "addr-c"})), []string{sameRoot}, "  container box:" + here},
		{"a command no session used", "", str("sh -c 'touch " + mark + "'"), nil, ""},
		{"a URL no session used", "", str("http://127.0.0.1:1"), nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.t = t
			got, out := r.list(here, tc.cfg, tc.flag)
			if !slices.Equal(got, tc.want) {
				t.Errorf("listed %v, want %v\n%s", got, tc.want, out)
			}
			for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
				if line == "" {
					continue
				}
				id := strings.Fields(line)[2]
				// The --box session over here says where its tools acted.
				at := tc.at
				if id == placed {
					at = placedAt
				}
				if !strings.HasSuffix(line, filepath.Join(r.root, "sessions", id)+at) {
					t.Errorf("line %q, want it to end with the session's path and %q", line, at)
				}
			}
			if slices.Contains(got, oldBox) {
				t.Errorf("a session recorded before the workspace was found: %s", oldBox)
			}
		})
	}
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Errorf("dax sessions list ran the executor's command: %v", err)
	}
}

// A box whose profile has no MCP unit that mounts files runs its sessions in a
// place the place maker makes, so dax sessions list shows the project's --box
// sessions beside this machine's, as with no box config. A box whose profile
// has a unit that mounts files runs on the box host, whose address lists its
// own sessions, not the place's.
func TestListShowsTheBoxPlaceOfAPlaceMakerBox(t *testing.T) {
	h := home(t)
	r := listRig{t: t, root: filepath.Join(t.TempDir(), "sessions")}
	here := t.TempDir()
	local := r.recordNamed(here, nil, "", "the local one")
	pb, err := projectBox(here)
	if err != nil {
		t.Fatal(err)
	}
	st, err := cas.Open(r.root)
	if err != nil {
		t.Fatal(err)
	}
	// The place's root, and a session started below it: the listing goes by
	// the place's ref, whatever the session's cwd in the place.
	const placeRoot = "/work"
	placeWS := json.RawMessage(`{"kind":"container","ref":"` + pb.Name + `","root":"` + placeRoot + `","instance":"abc"}`)
	ps, err := st.Create(context.Background(), agentsession.Header{CWD: placeRoot + "/sub", Extra: map[string]json.RawMessage{"dax:workspace": placeWS}})
	if err != nil {
		t.Fatal(err)
	}
	placed := ps.Header().ID
	// The place's session is named as /name names one: an info entry.
	if _, err := st.Append(context.Background(), placed, &agentsession.InfoEntry{Name: "the place one"}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	// The box host config as the box file names it: a workspace unit only, or
	// one more unit that the profile runs as an MCP server.
	hostOf := func(name, body string) string {
		p := filepath.Join(t.TempDir(), name)
		write(t, p, body)
		return p
	}
	plainHost := hostOf("box-host.json", `{"units":{"workspace":{"kind":"workspace","image":"golang:1.26-bookworm"}},"profiles":{"default":{"workspace":"workspace"}}}`)
	mcpHost := hostOf("box-host-mcp.json", `{"units":{"workspace":{"kind":"workspace","image":"golang:1.26-bookworm"},"gh":{"kind":"mcp","image":"node:24","command":["gh-mcp"]}},"profiles":{"default":{"workspace":"workspace","mcp":["gh"]}}}`)
	mountHost := hostOf("box-host-mount.json", `{"units":{"workspace":{"kind":"workspace","image":"golang:1.26-bookworm"},"gh":{"kind":"mcp","image":"node:24","command":["gh-mcp"],"files":{"project":"ro"}}},"profiles":{"default":{"workspace":"workspace","mcp":["gh"]}}}`)
	boxCfg := func(name, hostPath string) string {
		p := filepath.Join(h, name)
		write(t, p, `{"box":{"host_config":"`+hostPath+`"}}`)
		return p
	}
	for _, tc := range []struct {
		name string
		cfg  string
		want []string
	}{
		{"a place maker box lists the place's session", boxCfg("place.json", plainHost), []string{local, placed}},
		{"a box whose unit mounts nothing is a place too", boxCfg("mcp.json", mcpHost), []string{local, placed}},
		{"a box with a unit that mounts files lists the box host's sessions", boxCfg("mount.json", mountHost), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.t = t
			slices.Sort(tc.want)
			got, out := r.list(here, tc.cfg, nil)
			if !slices.Equal(got, tc.want) {
				t.Errorf("listed %v, want %v\n%s", got, tc.want, out)
			}
			if slices.Contains(got, placed) && !strings.Contains(out, "  container "+pb.Name+":"+placeRoot) {
				t.Errorf("the place's session does not say where its tools acted:\n%s", out)
			}
			// Each listed session's name is on its own line, the place's
			// too: the names are read for the kept sessions (fillNames).
			named := map[string]string{local: "the local one", placed: "the place one"}
			for _, line := range strings.Split(out, "\n") {
				for id, name := range named {
					if strings.Contains(line, id) && !strings.Contains(line, `"`+name+`"`) {
						t.Errorf("session %s is listed without its name %q: %q", id, name, line)
					}
				}
			}
		})
	}
}

// A box whose host config does not load is an error for dax sessions list:
// the listing cannot tell whether its sessions run in a place, so it does
// not guess the box host's address.
func TestListFailsOnABrokenBoxHostConfig(t *testing.T) {
	h := home(t)
	r := listRig{t: t, root: filepath.Join(t.TempDir(), "sessions")}
	here := t.TempDir()
	broken := filepath.Join(t.TempDir(), "box-host.json")
	write(t, broken, `{"units": `)
	cfg := filepath.Join(h, "broken.json")
	write(t, cfg, `{"box":{"host_config":"`+broken+`"}}`)
	var out bytes.Buffer
	err := runList(context.Background(), &out, r.root, here, cfg, config.Flags{})
	if err == nil || !strings.HasPrefix(err.Error(), "sessions list: the box host config: ") {
		t.Fatalf("dax sessions list over a broken host config = %v, want the host config's error", err)
	}
	if out.Len() != 0 {
		t.Errorf("dax sessions list printed %q beside the error", out.String())
	}
}

// A --box session recorded before the place maker, by the box host's
// `dax execute --project <box name> --ref <image digest>`: its workspace is
// the box's container, its ref the box's name and its root the project's
// directory. The place-maker listing of the project lists it, as the
// project's own, and not a box of another project's name.
func TestListShowsABoxHostSessionOfTheProject(t *testing.T) {
	h := home(t)
	r := listRig{t: t, root: filepath.Join(t.TempDir(), "sessions")}
	here := t.TempDir()
	pb, err := projectBox(here)
	if err != nil {
		t.Fatal(err)
	}
	st, err := cas.Open(r.root)
	if err != nil {
		t.Fatal(err)
	}
	// The box host's shape: the container, named by the project's box name,
	// with the project's directory as its root.
	boxHostWS := func(ref string) json.RawMessage {
		return json.RawMessage(`{"kind":"container","ref":"` + ref + `","root":"` + here + `","instance":"6f1c2b9a"}`)
	}
	create := func(ref string) string {
		s, err := st.Create(context.Background(), agentsession.Header{CWD: here, Extra: map[string]json.RawMessage{"dax:workspace": boxHostWS(ref)}})
		if err != nil {
			t.Fatal(err)
		}
		return s.Header().ID
	}
	ours := create(pb.Name)
	theirs := create(dbox.NameFor(filepath.Join(t.TempDir(), "other")))
	st.Close()

	hostPath := filepath.Join(t.TempDir(), "box-host.json")
	write(t, hostPath, `{"units":{"workspace":{"kind":"workspace","image":"golang:1.26-bookworm"}},"profiles":{"default":{"workspace":"workspace"}}}`)
	cfg := filepath.Join(h, "place.json")
	write(t, cfg, `{"box":{"host_config":"`+hostPath+`"}}`)
	got, out := r.list(here, cfg, nil)
	if !slices.Contains(got, ours) {
		t.Errorf("the box host's session of the project is not listed: %v\n%s", got, out)
	}
	if slices.Contains(got, theirs) {
		t.Errorf("another project's box host session is listed: %v", got)
	}
}
