package agent

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses"
)

// unrenamed are the two names of the session workspace's servers of names,
// each kept.
func unrenamed(names ...string) []offeredName {
	out := make([]offeredName, len(names))
	for i, n := range names {
		out[i] = offeredName{offeredKey{"", n}, n}
	}
	return out
}

func TestFinalNames(t *testing.T) {
	ws := func(names ...string) offeredList { return offeredList{from: "", by: "the workspace", names: names} }
	from := func(f string, names ...string) offeredList {
		return offeredList{from: f, by: "the servers workspace " + f, names: names}
	}
	long := strings.Repeat("a", 30)
	for _, tc := range []struct {
		name     string
		config   []string
		lists    []offeredList
		recorded map[offeredKey]string
		// want is "from/name=final" for each, in order; wantErr what the
		// error holds, every part.
		want    []string
		wantErr []string
	}{
		{name: "nothing offered", config: []string{"gh"}},
		{
			name:   "no clash keeps each name",
			config: []string{"mine"},
			lists:  []offeredList{ws("b", "a"), from("s", "c")},
			want:   []string{"/a=a", "/b=b", "s/c=c"},
		},
		{
			name:   "a config server's name",
			config: []string{"gh", "slack"},
			lists:  []offeredList{ws("gh"), from("s", "slack")},
			want:   []string{"/gh=gh-ws", "s/slack=slack-s"},
		},
		{
			name:   "a config server's name and an underscore",
			config: []string{"gh_"},
			lists:  []offeredList{ws("gh")},
			want:   []string{"/gh=gh-ws"},
		},
		{
			name:  "the session's workspace is first, then each servers workspace",
			lists: []offeredList{ws("p"), from("a", "p"), from("b", "p")},
			want:  []string{"/p=p", "a/p=p-a", "b/p=p-b"},
		},
		{
			name:   "one list's names are decided in their order",
			config: []string{"gh"},
			lists:  []offeredList{ws("gh-ws", "gh")},
			want:   []string{"/gh=gh-ws", "/gh-ws=gh-ws-ws"},
		},
		{
			name:    "a labelled name a config server has",
			config:  []string{"gh", "gh-ws"},
			lists:   []offeredList{ws("gh")},
			wantErr: []string{"your config's server gh", "the workspace's server gh", "cannot be called gh-ws", "your config's server gh-ws has it"},
		},
		{
			name:    "a labelled name another offered server has",
			lists:   []offeredList{ws("p", "p-s"), from("s", "p")},
			wantErr: []string{"the workspace's server p and the servers workspace s's server p", "cannot be called p-s", "the workspace's server p-s has it"},
		},
		{
			name:    "a labelled name too long for a server's",
			config:  []string{long},
			lists:   []offeredList{ws(long)},
			wantErr: []string{"your config's server " + long, "the workspace's server " + long, "not a server's name"},
		},
		{
			name:     "a recorded name is kept when the clash is gone",
			lists:    []offeredList{ws("gh")},
			recorded: map[offeredKey]string{{"", "gh"}: "gh-ws"},
			want:     []string{"/gh=gh-ws"},
		},
		{
			name:     "a recorded server keeps its own name against one placed before it",
			lists:    []offeredList{ws("p"), from("s", "p")},
			recorded: map[offeredKey]string{{"s", "p"}: "p"},
			want:     []string{"/p=p-ws", "s/p=p"},
		},
		{
			name:     "a new server declares a name one was renamed to",
			lists:    []offeredList{ws("p-s"), from("s", "p")},
			recorded: map[offeredKey]string{{"s", "p"}: "p-s"},
			wantErr:  []string{"mcp p-s", "newly offered", "the servers workspace s's server p"},
		},
		{
			name:     "a declared name recorded, a config server's now",
			config:   []string{"p"},
			lists:    []offeredList{ws("p")},
			recorded: map[offeredKey]string{{"", "p"}: "p"},
			want:     []string{"/p=p-ws"},
		},
		{
			name:     "a recorded name a config server now has",
			config:   []string{"gh-ws"},
			lists:    []offeredList{ws("gh")},
			recorded: map[offeredKey]string{{"", "gh"}: "gh-ws"},
			wantErr:  []string{"mcp gh-ws", "the session recorded", "the workspace's server gh", "your config's server gh-ws"},
		},
		{
			name:     "a newly offered server declares a recorded name of one gone",
			lists:    []offeredList{from("s", "gh-ws")},
			recorded: map[offeredKey]string{{"", "gh"}: "gh-ws"},
			wantErr:  []string{"the servers workspace s's server gh-ws", "newly offered", "the workspace's server gh"},
		},
		{
			name:     "a new server's clash does not take a recorded name",
			config:   []string{"p"},
			lists:    []offeredList{from("s", "p")},
			recorded: map[offeredKey]string{{"", "x"}: "p-s"},
			wantErr:  []string{"cannot be called p-s", "the workspace's server x has it"},
		},
		{
			name:     "a new server beside recorded ones",
			config:   []string{"q"},
			lists:    []offeredList{ws("p", "q")},
			recorded: map[offeredKey]string{{"", "p"}: "p"},
			want:     []string{"/p=p", "/q=q-ws"},
		},
		{
			name:     "a record of no server's name",
			recorded: map[offeredKey]string{{"", "p"}: "p__x"},
			wantErr:  []string{"not a server's name"},
		},
		{
			name:     "a record of one name for two",
			recorded: map[offeredKey]string{{"", "p"}: "x", {"s", "p"}: "x"},
			wantErr:  []string{"names both"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := finalNames(tc.config, tc.lists, tc.recorded)
			if len(tc.wantErr) > 0 {
				for _, want := range tc.wantErr {
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Fatalf("err = %v, want %q in it", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var said []string
			for _, n := range got {
				said = append(said, n.from+"/"+n.name+"="+n.final)
			}
			if !slices.Equal(said, tc.want) {
				t.Errorf("got %v, want %v", said, tc.want)
			}
		})
	}
}

// The header holds every offered server's names, renamed or not, and
// nothing for a session offered none.
func TestServerNamesRecord(t *testing.T) {
	if raw := serverNamesRecord(nil); raw != nil {
		t.Errorf("no server offered, recorded %s", raw)
	}
	if raw := serverNamesRecord(unrenamed("a")); string(raw) != `[{"from":"","name":"a","as":"a"}]` {
		t.Errorf("an unrenamed server, recorded %s", raw)
	}
	names := []offeredName{{offeredKey{"", "a"}, "a"}, {offeredKey{"s", "a"}, "a-s"}}
	raw := serverNamesRecord(names)
	if want := `[{"from":"","name":"a","as":"a"},{"from":"s","name":"a","as":"a-s"}]`; string(raw) != want {
		t.Errorf("recorded %s, want %s", raw, want)
	}
	h := agentsession.Header{}
	if got, err := recordedNames(h, nil); got != nil || err != nil {
		t.Errorf("a header with none: %v, %v", got, err)
	}
	h.Extra = map[string]json.RawMessage{headerServerNames: raw}
	got, err := recordedNames(h, nil)
	if want := map[offeredKey]string{{"", "a"}: "a", {"s", "a"}: "a-s"}; err != nil || !maps.Equal(got, want) {
		t.Errorf("read back %v, %v; want %v", got, err, want)
	}
}

// A configured server keeps its name, and each offered server that has it
// is renamed, in the session's tools, its listing and its record; a resume
// names them the same when the clash is gone, and is refused when a
// configured server has taken a recorded name.
func TestAClashRenamesAnOfferedServerAndAResumeKeepsItsName(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o := options(t, &scripted{})
	o.TrustMCP = true
	o.Workspace = serveWS(t, offeringOf(t, t.TempDir(), serversFile(t)), remote.ScopeRead, remote.ScopeWrite, remote.ScopeExec, remote.ScopeServers)
	o.ServersWorkspace = serveWS(t, offeringOf(t, t.TempDir(), serversFile(t)), remote.ScopeServers)
	o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true}}

	// pings are the servers whose ping the session's tools hold.
	pings := func(s *Session) []string {
		var out []string
		for _, n := range toolNames(s) {
			if server, ok := strings.CutSuffix(n, "__ping"); ok {
				out = append(out, strings.TrimPrefix(server, "mcp__"))
			}
		}
		slices.Sort(out)
		return out
	}
	listed := func(s *Session) []string {
		var out []string
		for _, m := range s.Info().MCP {
			out = append(out, m.Name+" "+string(m.Placement))
		}
		slices.Sort(out)
		return out
	}

	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := pings(s), []string{"p", "p-servers", "p-ws"}; !slices.Equal(got, want) {
		t.Errorf("tools of %v, want %v", got, want)
	}
	// The renamed servers are started by the names their workspaces know.
	for _, n := range []string{"mcp__p__ping", "mcp__p-ws__ping", "mcp__p-servers__ping"} {
		if out := leak(t, s, n); out != "pong" {
			t.Errorf("%s = %q", n, out)
		}
	}
	if got, want := listed(s), []string{"p host", "p-servers servers workspace", "p-ws offered"}; !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	if _, err := s.AddMCP(t.Context(), "p-ws", os.Args[0]); err == nil || !strings.Contains(err.Error(), "server p-ws offers tools under that name") {
		t.Errorf("/mcp add of a final name: %v", err)
	}
	h, _ := headerOf(t, o.Root, s)
	want := map[offeredKey]string{{"", "p"}: "p-ws", {"servers", "p"}: "p-servers"}
	if got, err := recordedNames(h, nil); err != nil || !maps.Equal(got, want) {
		t.Errorf("the header records %s, %v; want %v", h.Extra[headerServerNames], err, want)
	}
	// HeaderOf, which a runner's recorder is opened with, says the same.
	if got, err := recordedNames(HeaderOf(o), nil); err != nil || !maps.Equal(got, want) {
		t.Errorf("HeaderOf records %v, %v", got, err)
	}
	// The record names the servers its workspaces offered as they know them.
	if l := ServersWorkspacesOf(h); len(l) != 1 || !slices.Equal(l[0].Servers, []string{"p"}) {
		t.Errorf("servers workspaces recorded %+v", l)
	}
	id := s.ID()
	s.Close()

	// The clash gone, the names stay; the lists are trusted now.
	o.MCP, o.TrustMCP = nil, false
	r, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := pings(r), []string{"p-servers", "p-ws"}; !slices.Equal(got, want) {
		t.Errorf("resumed with tools of %v, want %v", got, want)
	}
	if _, err := r.AddMCP(t.Context(), "p-servers", os.Args[0]); err == nil {
		t.Error("/mcp add took a recorded name")
	}
	r.Close()

	o.MCP = []MCPServer{{Name: "p-ws", Command: os.Args[0], Host: true}}
	if r, err := Resume(t.Context(), o, id); err == nil || !strings.Contains(err.Error(), "your config's server p-ws has it now") {
		if r != nil {
			r.Close()
		}
		t.Errorf("resume with a configured server of a recorded name: %v", err)
	}
	// A recorded name stays its server's while it is not offered.
	o.MCP, o.ServersWorkspace = nil, nil
	r2, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if _, err := r2.AddMCP(t.Context(), "p-servers", os.Args[0]); err == nil {
		t.Error("/mcp add took the recorded name of a server not offered now")
	}

	// A session with no clash records the name it gave.
	plain := options(t, &scripted{})
	plain.TrustMCP = true
	plain.ServersWorkspace = serveWS(t, offeringOf(t, t.TempDir(), serversFile(t)), remote.ScopeServers)
	s3, err := New(t.Context(), plain)
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	h3, _ := headerOf(t, plain.Root, s3)
	if got, err := recordedNames(h3, nil); err != nil || !maps.Equal(got, map[offeredKey]string{{"servers", "p"}: "p"}) {
		t.Errorf("with no clash the header holds %s, %v", h3.Extra[headerServerNames], err)
	}
}

// A resume that decides a name the record does not hold writes the whole
// map, which the next resume goes by; one that decides nothing new writes
// nothing.
func TestAResumeRecordsTheNamesItDecides(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o := options(t, &scripted{})
	o.TrustMCP = true
	one := serveWS(t, offeringOf(t, t.TempDir(), serversFile(t)), remote.ScopeServers)
	two := serveWS(t, offeringOf(t, t.TempDir(), serversFileNamed(t, "q")), remote.ScopeServers)
	config := func(names ...string) []MCPServer {
		var out []MCPServer
		for _, n := range names {
			out = append(out, MCPServer{Name: n, Command: os.Args[0], Host: true})
		}
		return out
	}
	o.ServersWorkspace = one
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	s.Close()

	both := map[string]workspace.Workspace{"b": two}
	for _, step := range []struct {
		name    string
		config  []MCPServer
		besides map[string]workspace.Workspace
		// want are the servers' names the session holds, maps how many
		// maps its record holds after, the header's among them, and
		// refused what New's error holds.
		want    []string
		maps    int
		refused string
	}{
		{name: "a new clash renames", config: config("p"), want: []string{"p", "p-servers"}, maps: 2},
		{name: "and the next resume keeps the name", want: []string{"p-servers"}, maps: 2},
		{name: "a server not offered before is recorded", besides: both, want: []string{"p-servers", "q"}, maps: 3},
		{name: "once", besides: both, want: []string{"p-servers", "q"}, maps: 3},
		{name: "a recorded server whose declared name yours takes is renamed", config: config("q"), besides: both, want: []string{"p-servers", "q", "q-b"}, maps: 4},
		{name: "the latest map holds it", besides: both, want: []string{"p-servers", "q-b"}, maps: 4},
		{name: "a name it was renamed to is still refused yours", config: config("p-servers"), refused: "your config's server p-servers has it now", maps: 4},
	} {
		o.MCP, o.ServersWorkspaces = step.config, step.besides
		r, err := Resume(t.Context(), o, id)
		if step.refused != "" {
			if err == nil || !strings.Contains(err.Error(), step.refused) {
				t.Errorf("%s: err = %v, want %q", step.name, err, step.refused)
			}
			if err == nil {
				r.Close()
			}
		} else {
			if err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
			var got []string
			for _, m := range r.Info().MCP {
				got = append(got, m.Name)
			}
			slices.Sort(got)
			if !slices.Equal(got, step.want) {
				t.Errorf("%s: servers %v, want %v", step.name, got, step.want)
			}
			r.Close()
		}
		path, err := Project(t.Context(), o.Root, id, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		record, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(string(record), `"`+headerServerNames+`"`); got != step.maps {
			t.Errorf("%s: the record holds %d maps, want %d", step.name, got, step.maps)
		}
	}
}
