package dax

import (
	"bufio"
	"io"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/acp"
	"github.com/ChristopherDavenport/dax/policy"

	"github.com/ChristopherDavenport/agentsession"
)

// TestThePersonsClientIsAPerson: what the person sends from a client of their
// own is on the record as a person's, by the terminal and by an editor over
// ACP. What comes over A2A is an agent's
// (TestAnA2AConversationIsASessionOfItsOwn).
func TestThePersonsClientIsAPerson(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T) (*agent.Session, string) {
		dir := t.TempDir()
		s, err := agent.New(t.Context(), agent.Options{Model: "scripted", Streamer: &steps{}, Dir: dir, UserDir: t.TempDir(),
			Store: agentsession.NewMemoryStore(), Extensions: []extension.Extension{coding.New(0)}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s, dir
	}
	for name, tc := range map[string]struct {
		send   func(t *testing.T) *agent.Session
		source string
	}{
		"the REPL": {func(t *testing.T) *agent.Session {
			s, _ := open(t)
			pr, pw := io.Pipe()
			out := &syncBuf{}
			done := make(chan error, 1)
			f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(pr), out: out}
			go func() { done <- f.Run(t.Context(), s) }()
			_, _ = pw.Write([]byte("hello\n"))
			waitIn(t, out, "all done")
			pw.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			return s
		}, "terminal"},
		"the terminal client": {func(t *testing.T) *agent.Session {
			r := startTUI(t, &steps{}, policy.Rules{}, nil)
			r.type_("hello\r")
			r.waitOutput("all done")
			r.quit()
			return r.sess
		}, "terminal"},
		"an editor": {func(t *testing.T) *agent.Session {
			s, dir := open(t)
			e := startACP(t, s, dir)
			e.call(acp.MethodInitialize, acp.InitializeRequest{ProtocolVersion: 1})
			e.call(acp.MethodSessionNew, acp.NewSessionRequest{CWD: dir})
			e.call(acp.MethodSessionPrompt, acp.PromptRequest{SessionID: s.ID(), Prompt: []acp.ContentBlock{acp.Text("hello")}})
			e.stop()
			return s
		}, "acp"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var from []string
			for _, e := range tc.send(t).Kit.Session().Entries() {
				if r, ok := e.(*agentsession.RunEntry); ok && r.Trigger != nil {
					from = append(from, r.Trigger.Kind+" "+r.Trigger.Source)
				}
			}
			if !slices.Equal(from, []string{"human " + tc.source}) {
				t.Errorf("the run is from %q, want a person at %q", from, tc.source)
			}
		})
	}
}
