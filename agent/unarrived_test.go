package agent

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// eachOnce makes the calls of the first message it has a script for, each
// once, whatever results come after.
type eachOnce map[string][][2]string

func (m eachOnce) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	first, made := "", 0
	for _, it := range sentInput(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			if _, ok := m[v.Text()]; ok && first == "" && v.Role == openresponses.RoleUser {
				first = v.Text()
			}
		case *openresponses.FunctionCall:
			made++
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if calls := m[first]; made < len(calls) {
		call, err := em.FunctionCall("", calls[made][0])
		if err != nil {
			return err
		}
		if err := call.Arguments(calls[made][1]); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// lateResultIn is the call whose late result e holds, "" where it holds none.
func lateResultIn(e agentsession.Entry) (string, *openresponses.FunctionCallOutput) {
	var it openresponses.Item
	switch v := e.(type) {
	case *agentsession.ItemEntry:
		it = v.Item
	case *agentsession.QueuedEntry:
		it = v.Item
	}
	out, ok := it.(*openresponses.FunctionCallOutput)
	if !ok {
		return "", nil
	}
	if _, late := agentsession.LateOf(out); !late {
		return "", nil
	}
	return out.CallID, out
}

const unarrived = "did not reach this conversation"

// A made agent's work is two tasks: the message the main agent sent it, on
// the main record, and the command it left, on its own. A resume says of
// neither that its result did not reach the conversation where it did. Where
// dax's take-up has ended the command as lost, its result did not, and a
// later resume of the agent's record says so.
func TestOnlyAResultThatDidNotArriveIsSaidNotTo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, command string
		// lost picks the late result the first dax is killed writing.
		lost func(output string) bool
		// unarrived is how many results the made agent's record is told of
		// as not having reached it.
		unarrived int
	}{
		{name: "delivered", command: "sleep 2; echo from-the-command"},
		{name: "the command's result unwritten", command: "sleep 2; echo from-the-command", unarrived: 1,
			lost: func(out string) bool { return strings.Contains(out, "exited 0") }},
		{name: "the agent's answer unwritten", command: "sleep 2; echo from-the-command",
			lost: func(out string) bool { return !strings.Contains(out, "exited 0") }},
		{name: "still open", command: "sleep 30; echo from-the-command", unarrived: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := waitingBase(t)
			o := madeAgentOptions(base, eachOnce{
				"go":   askPeer("work", map[string]any{"tools": []string{"background"}}),
				"work": {{"background", `{"action":"start","command":"` + tc.command + `"}`}},
			})
			mem := agentsession.NewMemoryStore()
			var killed atomic.Bool
			died := make(chan struct{})
			die := sync.OnceFunc(func() {
				killed.Store(true)
				close(died)
			})
			o.Root, o.Store = "", &diesAt{Store: mem, at: func(e agentsession.Entry) bool {
				if _, out := lateResultIn(e); out != nil && tc.lost != nil && tc.lost(out.Output.String()) {
					die()
				}
				return killed.Load()
			}}
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			id := s.ID()
			switch {
			case tc.name == "delivered":
				if _, err := promptOn(t.Context(), s, "go", nil); err != nil {
					t.Fatal(err)
				}
			default:
				if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
					t.Fatal(err)
				}
				if tc.lost == nil {
					waitCond(t, "the command to be open", func() bool { return commandOpen(t.Context(), s) })
					die()
				}
				<-died
			}
			_ = s.Close()

			o.Store = mem
			r, err := Resume(t.Context(), o, id)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Prompt(t.Context(), openresponses.UserText("go on")); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}

			// Each record resumed once more, the made agent's among them, which dax
			// reads so only while a task of it is open.
			var ids []string
			for sum, err := range mem.List(t.Context(), agentsession.ListFilter{}) {
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, sum.Header.ID)
			}
			for _, sid := range ids {
				if _, _, err := session.Resume(t.Context(), mem, sid); err != nil {
					t.Fatal(err)
				}
				sess, err := mem.Open(t.Context(), sid)
				if err != nil {
					t.Fatal(err)
				}
				whose, want := "the made agent's", tc.unarrived
				if sid == id {
					whose, want = "the main", 0
				}
				arrived, said := map[string]bool{}, map[string]string{}
				for _, e := range sess.Entries() {
					call, out := lateResultIn(e)
					switch {
					case out == nil:
					case strings.Contains(out.Output.String(), unarrived):
						said[call] = out.Output.String()
					default:
						arrived[call] = true
					}
				}
				for call, text := range said {
					if arrived[call] {
						t.Errorf("%s record says %q of a result it holds", whose, text)
					}
				}
				if len(said) != want {
					t.Errorf("%s record says of %d results that they did not arrive, want %d: %q", whose, len(said), want, said)
				}
				if tc.name == "delivered" && len(arrived) != 1 {
					t.Errorf("%s record holds %d late results, want the one", whose, len(arrived))
				}
			}
		})
	}
}
