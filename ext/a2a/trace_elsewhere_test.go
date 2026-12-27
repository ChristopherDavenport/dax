package a2a_test

// What is not of the trails trace_test.go walks: what an agent of another system
// is not told, and what the record of an earlier dax leaves out.

import (
	"bytes"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
)

// TestNothingOfOursGoesToAnAgentElsewhere: an agent dax made is told where its
// words were written, and a configured one is not: no request to it holds a
// session, an entry, a call or a directory of ours.
func TestNothingOfOursGoesToAnAgentElsewhere(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var sent []string
	up := serveWith(t, asking{}, serveOpts{route: func(_ http.ResponseWriter, req *http.Request) bool {
		b, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(b))
		mu.Lock()
		defer mu.Unlock()
		var head strings.Builder
		_ = req.Header.Write(&head)
		sent = append(sent, req.URL.String()+"\n"+head.String()+string(b))
		return false
	}})
	m := speaking(map[string][][2]string{"main": {
		made("scout", "S", ""), sendAgent("scout", "ASK-1"),
		sendAgent("painter", "ASK-2"), {daxa2a.AgentSendTool, agentCall("painter", "ASK-3", `,"task":"$TASK"`)},
		{daxa2a.AgentReadTool, `{"agent":"painter","task":"$TASK"}`}, sendAgent("painter", "ASK-4"), {daxa2a.AgentCancelTool, `{"agent":"painter","task":"$TASK"}`},
	}, "S": nil})
	s, o, _ := rolesSession(t, m, func(o *agent.Options) {
		o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
		o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: patience})}
	})
	outs := answered(t, s, agent.Rules{})
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(sent, "\n")
	for _, w := range []string{"ASK-2", "ASK-3", "ASK-4", "cancel"} {
		if !strings.Contains(strings.ToLower(all), strings.ToLower(w)) {
			t.Fatalf("no request holds %q, so nothing is shown; the calls came to %q", w, outs)
		}
	}
	ours := map[string]string{"agentturn.origin": "an origin", o.Dir: "the directory", o.UserDir: "the user's directory"}
	for _, one := range trailsOf(t, o.Store, s.ID()).all {
		ours[one.ID()] = "a session"
		for _, e := range one.Entries() {
			ours[strings.TrimPrefix(e.Base().ID, "sha256:")] = "an entry"
			if it, ok := e.(*agentsession.ItemEntry); ok {
				if c, ok := it.Item.(*openresponses.FunctionCall); ok {
					ours[c.CallID] = "a call"
				}
			}
		}
	}
	for word, what := range ours {
		if strings.Contains(all, word) {
			t.Errorf("a request to the agent elsewhere holds %s of ours: %q", what, word)
		}
	}
}

// TestAnOlderSessionIsTracedAsFarAsItGoes: a session an earlier dax recorded,
// with an agent it made and one elsewhere (testdata, made by those versions),
// opens, goes on and is walked. What it goes on with is traced whole, and where
// the old part has no link the walk says so.
func TestAnOlderSessionIsTracedAsFarAsItGoes(t *testing.T) {
	t.Parallel()
	const (
		elsewhere = "delegated session held in another system"
		noPoint   = "no point named in the session"
		noCallee  = "work that went on after its call, with no callee recorded"
		unnamed   = ": nothing names where it was written"
	)
	for _, tc := range []struct {
		version string
		// stops are where the walk back over the old part ends, the latest first,
		// and broken the words of it that lead to no writer.
		stops, broken []string
	}{
		{
			// It linked both agents, the one it made as one of a system called
			// inprocess.
			"v0.0.112",
			[]string{"late output of peer_send: " + elsewhere, "output of peer_send: " + elsewhere, "interim output of peer_send: " + elsewhere, "link: " + noPoint},
			[]string{"main: late output of peer_send: WORD-S1" + unnamed, "main: link: subsession: " + noPoint, "scout: message: ASK-1" + unnamed},
		},
		{
			// It linked neither. The walk says nothing of the output of a call that
			// ended within its turn: it cannot know that another model wrote it.
			"v0.0.113",
			[]string{"late output of agent_send: " + noCallee, "link: " + noPoint},
			[]string{"main: output of agent_send: WORD-painter" + unnamed, "main: late output of agent_send: WORD-S1" + unnamed, "main: link: subsession: " + noPoint, "scout: message: ASK-1" + unnamed},
		},
	} {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()
			root, id := filepath.Join(t.TempDir(), "sessions"), ""
			for _, name := range []string{"scout", "main"} {
				var err error
				if id, err = agent.Import(t.Context(), root, filepath.Join("testdata", tc.version, name+".jsonl")); err != nil {
					t.Fatal(err)
				}
			}
			store, err := cas.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.Close() })
			o, _ := rolesOptions(speaking(map[string][][2]string{"main": {sendAgent("scout", "ASK-3")}, "S": nil}), store, t.TempDir(), t.TempDir())
			s, err := agent.Resume(t.Context(), o, id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			old := s.Kit.Session().Leaf()
			answered(t, s, agent.Rules{})

			tr := trailsOf(t, store, id)
			main := tr.all[0]
			var stops []string
			for _, st := range tr.trace(t, main, old) {
				if st.Err == nil {
					continue
				}
				at := "link"
				if it, ok := entryOf(t, main, st.Entry).(*agentsession.ItemEntry); ok {
					at = kindOf(main.Path(it.ID), it.Item)
				}
				stops = append(stops, at+": "+strings.TrimPrefix(st.Err.Error(), "agentsession: "))
			}
			if !slices.Equal(stops, tc.stops) {
				t.Errorf("the old trail stops at\n%q, want\n%q", stops, tc.stops)
			}
			came, broken := tr.follow(t)
			if !slices.Equal(broken, tc.broken) {
				t.Errorf("the trail breaks at\n%q, want\n%q", broken, tc.broken)
			}
			if !slices.Contains(came, "scout: message: ASK-3") {
				t.Errorf("the agent of the old session was not sent to; what came in: %q", came)
			}
		})
	}
}

func entryOf(t *testing.T, s *agentsession.Session, id string) agentsession.Entry {
	t.Helper()
	e, ok := s.Entry(id)
	if !ok {
		t.Fatalf("%s holds no entry %s", s.ID(), id)
	}
	return e
}
