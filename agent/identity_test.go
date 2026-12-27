package agent

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
)

// headerOf is the session's header as the store lists it, and the
// header file as written.
func headerOf(t *testing.T, root string, s *Session) (agentsession.Header, string) {
	t.Helper()
	sums, err := List(context.Background(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(sums, func(sum agentsession.Summary) bool { return sum.Header.ID == s.ID() })
	if i < 0 {
		t.Fatalf("%s is not listed", s.ID())
	}
	raw, err := os.ReadFile(filepath.Join(s.Path(), "header"))
	if err != nil {
		t.Fatal(err)
	}
	return sums[i].Header, string(raw)
}

// Every new session's header records its workspace, and one whose
// tools run through an executor the address that reached it, hashed:
// the command's argv or the URL, never written out.
func TestTheHeaderRecordsTheWorkspaceAndTheExecutor(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	type made struct {
		o       Options
		addr    string   // the executor's identity; "" for none
		secrets []string // what the header must not hold
	}
	for _, tc := range []struct {
		name string
		make func(t *testing.T) made
		want func(o Options) recordedWorkspace
	}{
		{"this machine", func(t *testing.T) made {
			return made{o: options(t, &scripted{})}
		}, func(o Options) recordedWorkspace {
			// This machine's directory names this machine (review M2).
			host, _ := workspace.NewLocal(o.Dir, nil)
			defer host.Close()
			return recordedWorkspace{Kind: workspace.KindLocal, Root: o.Dir, Host: host.Descriptor().Host}
		}},
		{"a command", func(t *testing.T) made {
			box := t.TempDir()
			argv := testExecutorArgv(box, "--token=hunter2")
			ex, err := openCommand(ctx, argv, LaunchOptions{}, testClient)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { ex.Close() })
			o := options(t, &scripted{})
			o.Extensions, o.Executor = []extension.Extension{coding.New(0)}, ex
			return made{o: o, addr: executorCommandID(argv), secrets: []string{"hunter2", os.Args[0]}}
		}, func(o Options) recordedWorkspace {
			return recordedWorkspace{Kind: workspace.KindContainer, Ref: "box", Root: o.Executor.Workspace().Root()}
		}},
		{"a URL", func(t *testing.T) made {
			b := newRemoteBox(t)
			done := make(chan struct{})
			ts := httptest.NewServer(offer.Handler(b.srv, done))
			t.Cleanup(func() {
				close(done)
				ts.CloseClientConnections()
				ts.Close()
			})
			endpoint := ts.URL + "/"
			ex, err := OpenWorkspace(ctx, URLWorkspace(endpoint), testClient)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { ex.Close() })
			return made{o: remoteOptions(t, &scripted{}, ex), addr: executorURLID(ts.URL), secrets: []string{strings.TrimPrefix(ts.URL, "http://")}}
		}, func(Options) recordedWorkspace {
			return recordedWorkspace{Kind: workspace.KindContainer, Ref: "box", Root: "/work"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.make(t)
			s, err := New(ctx, m.o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			h, raw := headerOf(t, m.o.Root, s)
			var ws recordedWorkspace
			if err := json.Unmarshal(h.Extra[headerWorkspace], &ws); err != nil || ws != tc.want(m.o) {
				t.Errorf("%s = %s, want %+v (%v)", headerWorkspace, h.Extra[headerWorkspace], tc.want(m.o), err)
			}
			if h.CWD != ws.Root {
				t.Errorf("cwd %q, workspace root %q", h.CWD, ws.Root)
			}
			got, ok := h.Extra[headerExecutor]
			switch {
			case m.addr == "" && ok:
				t.Errorf("a session here records an executor: %s", got)
			case m.addr != "":
				var mark executorMark
				if err := json.Unmarshal(got, &mark); err != nil || mark.SHA256 != m.addr || len(mark.SHA256) != 64 {
					t.Errorf("%s = %s, want the hash %s", headerExecutor, got, m.addr)
				}
				// The listing by that address finds it, in its workspace.
				d, sums, err := listExecutor(ctx, m.o.Root, m.addr)
				want := tc.want(m.o)
				if err != nil || d != (workspace.Descriptor{Kind: want.Kind, Ref: want.Ref, Root: want.Root}) || len(sums) != 1 || sums[0].Header.ID != s.ID() {
					t.Errorf("listed by its address: %+v, %d sessions, %v", d, len(sums), err)
				}
			}
			for _, secret := range m.secrets {
				if strings.Contains(raw, secret) {
					t.Errorf("the header holds %q: %s", secret, raw)
				}
			}
		})
	}
}

// An address is the same executor however it is spelled where the
// spelling cannot matter, and another in every other way.
func TestAnExecutorsAddressIsItsArgvOrItsURL(t *testing.T) {
	t.Parallel()
	same := [][2]string{
		{executorURLID("http://127.0.0.1:7777"), executorURLID("HTTP://127.0.0.1:7777/")},
		{executorURLID("https://Box.example:7000/mcp"), executorURLID(" https://box.example:7000/mcp ")},
		{executorCommandID([]string{"ssh", "box", "dax execute"}), executorCommandID([]string{"ssh", "box", "dax execute"})},
	}
	for _, p := range same {
		if p[0] != p[1] {
			t.Errorf("%s != %s", p[0], p[1])
		}
	}
	differ := []string{
		executorURLID("http://127.0.0.1:7777"),
		executorURLID("http://127.0.0.1:7778"),
		executorURLID("https://127.0.0.1:7777"),
		executorURLID("http://127.0.0.1:7777/mcp"),
		executorCommandID([]string{"ssh", "box", "dax", "execute"}),
		executorCommandID([]string{"ssh", "box", "dax execute"}),
		executorCommandID([]string{"ssh box", "dax", "execute"}),
		// A URL given as a command is another address.
		executorCommandID([]string{"http://127.0.0.1:7777"}),
	}
	seen := map[string]bool{}
	for _, id := range differ {
		if seen[id] {
			t.Errorf("two addresses share %s", id)
		}
		seen[id] = true
	}
}

// The hashes recorded for an address are these bytes, as sessions already on
// disk hold them: a resume finds them by these. Each is the SHA-256 of the
// JSON beside it.
func TestTheRecordedAddressHashesDoNotChange(t *testing.T) {
	t.Parallel()
	argv := []string{"ssh", "box", "dax execute"}
	const endpoint = " HTTPS://Box.Example:7000/ "
	target, err := connect.ParseSSH("ssh://me@box.example:2222/srv/app/")
	if err != nil {
		t.Fatal(err)
	}
	command, err := CommandWorkspace(argv, LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	overSSH, err := SSHWorkspace(target, SSHOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		w    Workspace
		id   string // as ListExecutor, ListExecutorURL and ListExecutorSSH look it up
		want string
	}{
		// {"command":["ssh","box","dax execute"]}
		{"a command", command, executorCommandID(argv), "61c871b37a90b2f66aa34ca416729eb5eafc9372efaaf814e8b9946cea65980b"},
		// {"url":"https://box.example:7000"}
		{"a URL", URLWorkspace(endpoint), executorURLID(endpoint), "863d207e439b97e3e98091a6f80c9eff5f4f43496af88aeaae5367f0793308d4"},
		// {"ssh":"ssh://box.example:2222/srv/app"}
		{"ssh", overSSH, sshID(target), "58fc1230eac07c3a3d4053ca1768737445e4e563f2366ead4b2771ca288b46ae"},
	} {
		if got := hashAddress(tc.w.Address); got != tc.want || tc.id != tc.want {
			t.Errorf("%s: the header records %s and a listing looks up %s, want %s", tc.name, got, tc.id, tc.want)
		}
	}
}

// A listing keeps the sessions in its workspace: a sub-agent's session
// records only its parent's cwd, so it is in its parent's workspace,
// and a session recorded before dax wrote one is this machine's at its
// cwd.
func TestAListingKeepsTheSessionsOfItsWorkspace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := agentsession.NewMemoryStore()
	box := workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"}
	here := workspace.Descriptor{Kind: workspace.KindLocal, Root: "/work"}
	raw := func(d workspace.Descriptor) map[string]json.RawMessage {
		data, _ := json.Marshal(recordedWorkspace{Kind: d.Kind, Ref: d.Ref, Root: d.Root})
		return map[string]json.RawMessage{headerWorkspace: data}
	}
	create := func(h agentsession.Header) string {
		t.Helper()
		s, err := st.Create(ctx, h)
		if err != nil {
			t.Fatal(err)
		}
		return s.Header().ID
	}
	inBox := create(agentsession.Header{CWD: "/work", Extra: raw(box)})
	child := create(agentsession.Header{CWD: "/work", ParentSession: inBox, SpawnedBy: "call_1"})
	grandchild := create(agentsession.Header{CWD: "/work", ParentSession: child, SpawnedBy: "call_2"})
	local := create(agentsession.Header{CWD: "/work", Extra: raw(here)})
	localChild := create(agentsession.Header{CWD: "/work", ParentSession: local, SpawnedBy: "call_3"})
	old := create(agentsession.Header{CWD: "/work"})
	elsewhere := create(agentsession.Header{CWD: "/srv", Extra: raw(workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/srv"})})
	for _, tc := range []struct {
		in   workspace.Descriptor
		want []string
	}{
		{box, []string{inBox, child, grandchild}},
		{here, []string{local, localChild, old}},
	} {
		sums, err := listIn(ctx, st, agentsession.ListFilter{CWD: tc.in.Root}, &tc.in)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range sums {
			got = append(got, s.Header.ID)
		}
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Errorf("in %+v: %v, want %v", tc.in, got, tc.want)
		}
		if slices.Contains(got, elsewhere) {
			t.Errorf("in %+v: the session at /srv", tc.in)
		}
	}
}

// A --box session's tools act in the place made over its project's
// directory: the place records the project's box name as its ref, and
// the session's header cwd is the place's root, not that directory. A
// listing of the directory with that ref lists the place's sessions (its
// sub-sessions with them) and this machine's there, and no other: another
// directory's place, its sessions, and a container named otherwise. A
// listing with no ref lists no place.
func TestAListingKeepsTheBoxPlaceMadeOverItsDir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const placeRoot = "/work"
	projDir, otherDir := t.TempDir(), t.TempDir()
	projRef, otherRef := "dax-proj-1a2b3c4d", "dax-proj-5e6f7a8b"
	place := func(ref string) recordedWorkspace {
		return recordedWorkspace{Kind: workspace.KindContainer, Ref: ref, Root: placeRoot, Instance: "abc"}
	}
	raw := func(w recordedWorkspace) map[string]json.RawMessage {
		data, _ := json.Marshal(w)
		return map[string]json.RawMessage{headerWorkspace: data}
	}
	root := filepath.Join(t.TempDir(), "sessions")
	st, err := openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	create := func(h agentsession.Header) string {
		t.Helper()
		s, err := st.Create(ctx, h)
		if err != nil {
			t.Fatal(err)
		}
		return s.Header().ID
	}
	inPlace := create(agentsession.Header{CWD: placeRoot, Extra: raw(place(projRef))})
	child := create(agentsession.Header{CWD: placeRoot, ParentSession: inPlace, SpawnedBy: "call_1"})
	inOther := create(agentsession.Header{CWD: placeRoot, Extra: raw(place(otherRef))})
	local := create(agentsession.Header{CWD: projDir, Extra: raw(recordedWorkspace{Kind: workspace.KindLocal, Root: projDir})})
	old := create(agentsession.Header{CWD: projDir})
	localOther := create(agentsession.Header{CWD: otherDir, Extra: raw(recordedWorkspace{Kind: workspace.KindLocal, Root: otherDir})})
	named := create(agentsession.Header{CWD: placeRoot, Extra: raw(recordedWorkspace{Kind: workspace.KindContainer, Ref: "dax-other-00000000", Root: placeRoot})})
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		dir      string
		placeRef string
		want     []string // ListWorkspaces with the place's ref
		plain    []string // List, which names no place
	}{
		{"the directory of the place: its sub-session, this machine's sessions there", projDir, projRef, []string{inPlace, child, local, old}, []string{local, old}},
		{"another directory: its own place and its own sessions", otherDir, otherRef, []string{inOther, localOther}, []string{localOther}},
		{"a directory with no session", t.TempDir(), "dax-proj-00000000", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listed, err := ListWorkspaces(ctx, root, tc.dir, tc.placeRef)
			if err != nil {
				t.Fatal(err)
			}
			sums, err := List(ctx, root, tc.dir)
			if err != nil {
				t.Fatal(err)
			}
			var got, viaList []string
			for _, l := range listed {
				got = append(got, l.Header.ID)
			}
			for _, s := range sums {
				viaList = append(viaList, s.Header.ID)
			}
			// Newest first: the store's order, merged.
			for i := 1; i < len(listed); i++ {
				if listed[i].Header.CreatedAt.After(listed[i-1].Header.CreatedAt) {
					t.Errorf("ListWorkspaces(%s) is not newest first at %d", tc.dir, i)
				}
			}
			slices.Sort(got)
			slices.Sort(viaList)
			want := slices.Clone(tc.want)
			slices.Sort(want)
			plain := slices.Clone(tc.plain)
			slices.Sort(plain)
			if !slices.Equal(got, want) {
				t.Errorf("ListWorkspaces(%s, %s) = %v, want %v", tc.dir, tc.placeRef, got, want)
			}
			if !slices.Equal(viaList, plain) {
				t.Errorf("List(%s) = %v, want %v", tc.dir, viaList, plain)
			}
			if slices.Contains(got, named) {
				t.Errorf("ListWorkspaces(%s) lists the container named otherwise", tc.dir)
			}
			// A sub-session is listed in its parent's workspace, the place.
			for _, l := range listed {
				if l.Header.ID == child && (l.Workspace.Kind != workspace.KindContainer || l.Workspace.Ref != projRef) {
					t.Errorf("the sub-session's workspace is %+v, want the place %s", l.Workspace, projRef)
				}
			}
		})
	}
}

// A session continued in another workspace than the one it was
// recorded in says so, naming both, even when their roots are one
// path; one continued where it was recorded does not, and one recorded
// before dax wrote the workspace is compared by its cwd, as before.
func TestResumingInAnotherWorkspaceSaysWhere(t *testing.T) {
	ctx := context.Background()
	inBox := func(t *testing.T, root string) Options {
		ex, _ := newRemoteBox(t).dial(t)
		o := remoteOptions(t, &scripted{}, ex)
		o.Root = root
		return o
	}
	here := func(t *testing.T, root string) Options {
		o := options(t, &scripted{})
		o.Root = root
		return o
	}
	for _, tc := range []struct {
		name       string
		record     func(t *testing.T, root string) (Options, string)
		resume     func(t *testing.T, root string) Options
		want       func(recorded, resumed Options) string // "" for no warning
		recordedIn string
	}{
		{"from a box to here", func(t *testing.T, root string) (Options, string) { return inBox(t, root), "" }, here,
			func(_, resumed Options) string {
				return "dax: session was recorded in container box:/work, continuing in " + resumed.Dir + "\n"
			}, ""},
		{"from here to a box", func(t *testing.T, root string) (Options, string) { return here(t, root), "" }, inBox,
			func(recorded, _ Options) string {
				return "dax: session was recorded in " + recorded.Dir + ", continuing in container box:/work\n"
			}, ""},
		{"from a box to the box", func(t *testing.T, root string) (Options, string) { return inBox(t, root), "" }, inBox,
			func(Options, Options) string { return "" }, ""},
		{"from here to here", func(t *testing.T, root string) (Options, string) { return here(t, root), "" }, func(t *testing.T, root string) Options { return Options{} },
			func(Options, Options) string { return "" }, ""},
		{"recorded before the workspace, at the box's root", nil, inBox,
			func(Options, Options) string { return "" }, "/work"},
		{"recorded before the workspace, elsewhere", nil, inBox,
			func(Options, Options) string {
				return "dax: session was recorded in /srv, continuing in container box:/work\n"
			}, "/srv"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "sessions")
			var recorded Options
			var id string
			if tc.record != nil {
				recorded, _ = tc.record(t, root)
				s, err := New(ctx, recorded)
				if err != nil {
					t.Fatal(err)
				}
				id = s.ID()
				s.Close()
			} else {
				st, err := openStore(root)
				if err != nil {
					t.Fatal(err)
				}
				s, err := st.Create(ctx, agentsession.Header{CWD: tc.recordedIn})
				if err != nil {
					t.Fatal(err)
				}
				id = s.Header().ID
				st.Close()
			}
			resumed := tc.resume(t, root)
			if resumed.Streamer == nil {
				// Here again, in the directory it was recorded in.
				resumed = recorded
			}
			var got syncBuffer
			restore := CaptureWarnings(&got)
			s, err := Resume(ctx, resumed, id)
			restore()
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			var warned []string
			for _, line := range strings.SplitAfter(got.String(), "\n") {
				if strings.Contains(line, "recorded in") {
					warned = append(warned, line)
				}
			}
			want := tc.want(recorded, resumed)
			switch {
			case want == "" && len(warned) > 0:
				t.Errorf("warned %q", warned)
			case want != "" && !slices.Equal(warned, []string{want}):
				t.Errorf("warned %q, want %q", warned, want)
			}
		})
	}
}

// A session an older dax recorded behind a box host still opens by its ID and
// is listed, by the project's place and with every session: the box host's
// header members are ignored, the address it was reached by among them.
// Continued in the project's place it says nothing of where it was; continued
// here, it says so.
func TestASessionRecordedOnABoxHostStillOpens(t *testing.T) {
	ctx := context.Background()
	const ref = "dax-proj-1a2b3c4d"
	root := filepath.Join(t.TempDir(), "sessions")
	dir := t.TempDir()
	marshal := func(v any) json.RawMessage {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	st, err := openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := st.Create(ctx, agentsession.Header{CWD: "/work", Extra: map[string]json.RawMessage{
		headerWorkspace: marshal(recordedWorkspace{Kind: workspace.KindContainer, Ref: ref, Root: "/work"}),
		headerExecutor:  marshal(executorMark{SHA256: executorCommandID([]string{"dax", "box", "serve", "--project", dir})}),
		"dax:box": json.RawMessage(`{"profile":"default","units":[
			{"name":"workspace","kind":"workspace","runtime":"runsc","files":"project rw","internet":"off","guard":"on: .git read-only"},
			{"name":"files","kind":"mcp","runtime":"runsc","files":"none","internet":"off"}]}`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	id := rec.Header().ID
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	listed := func() {
		t.Helper()
		for _, in := range []struct{ dir, ref string }{{dir, ref}, {"", ""}} {
			got, err := ListWorkspaces(ctx, root, in.dir, in.ref)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(got, func(l Listed) bool { return l.Header.ID == id && l.Workspace.Ref == ref }) {
				t.Errorf("ListWorkspaces(%q, %q) does not list the session: %+v", in.dir, in.ref, got)
			}
		}
	}
	listed()

	serve := inMemoryServe()
	serve.Descriptor.Ref = ref
	ex := inMemoryExecutor(t, Workspace{Made: true}, serve)
	for _, tc := range []struct {
		name  string
		o     Options
		moved bool
	}{
		{name: "in the project's place", o: offeredOptions(t, &scripted{}, ex)},
		{name: "here", o: options(t, &scripted{}), moved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var warned syncBuffer
			defer CaptureWarnings(&warned)()
			tc.o.Root = root
			s, err := Resume(ctx, tc.o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if s.ID() != id {
				t.Errorf("resumed %s, want %s", s.ID(), id)
			}
			if _, err := promptOn(ctx, s, "hi", nil); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(warned.String(), "session was recorded in"); got != tc.moved {
				t.Errorf("warned %q", warned.String())
			}
		})
	}
	listed()
}
