package agent

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// callsInTurn makes its calls one a request, from the first it is sent and
// whatever is answered there, and none after.
type callsInTurn struct {
	calls [][2]string
	made  int
}

func (m *callsInTurn) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if m.made == len(m.calls) {
		return (&oldTaskSeen{}).CreateStream(ctx, req, sink)
	}
	m.made++
	req.Input = nil
	return (&together{calls: m.calls[m.made-1 : m.made]}).CreateStream(ctx, req, sink)
}

var (
	heldWrite = [2]string{"write", `{"path":"a.txt","content":"a"}`}
	askedBash = [2]string{"bash", `{"command":"echo b > b.txt"}`}
)

// heldAloneSession is a session resumed in another process than the one that
// left a write held beside a bash line, which the rules now deny: nobody is
// asked about anything.
func heldAloneSession(t *testing.T, model openresponses.Streamer) (s *Session, written func() bool) {
	t.Helper()
	base := waitingBase(t)
	write(t, filepath.Join(base, "mode"), policy.ModeAcceptEdits)
	id := stoppedWaiting(t, base, [][2]string{heldWrite, askedBash})
	s, err := Resume(t.Context(), waitingOptions(base, model, policy.Rules{Deny: []string{"bash"}}, policy.ModeAcceptEdits), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if asked := HeldPermissions(s); len(asked) != 0 {
		t.Fatalf("asked about %+v", asked)
	}
	return s, func() bool { return fileExists(filepath.Join(base, "project", "a.txt")) }
}

// A held call a prompt went past runs when the model calls it again.
func TestAHeldCallPassedOverRunsWhenItIsCalledAgain(t *testing.T) {
	t.Parallel()
	s, written := heldAloneSession(t, &callsInTurn{calls: [][2]string{heldWrite}})
	if end, err := s.Prompt(t.Context(), openresponses.UserText("write it")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt: %+v, %v; want done", end, err)
	}
	if out := waitedOutputs(s)["write"]; !written() || !strings.HasPrefix(out, passedOverOutput) || out == passedOverOutput {
		t.Errorf("a.txt written: %v; the model reads of the two calls %q", written(), out)
	}
}

// A held call that the rules ask about, since a mode switch after the
// session opened, is the person's to answer: the prompt is refused, as it is
// while any question is open, and nothing of it is delivered.
func TestAPromptIsRefusedOnceAHeldCallAsks(t *testing.T) {
	t.Parallel()
	model := &oldTaskSeen{}
	s, written := heldAloneSession(t, model)
	if _, err := s.SetMode(t.Context(), policy.ModeDefault); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if end, err := s.Prompt(t.Context(), openresponses.UserText("hello")); !errors.Is(err, ErrHeld) {
			t.Fatalf("prompt: %+v, %v; want ErrHeld", end, err)
		}
	}
	if asked := HeldPermissions(s); len(asked) != 1 || asked[0].Call.Name != "write" || len(model.inputs) != 0 {
		t.Errorf("asked about %+v after %d model calls, want the write and none", asked, len(model.inputs))
	}
	approveAsked(t, s)
	if !written() {
		t.Error("the approved write did not run")
	}
	for _, it := range s.State().Transcript {
		if m, ok := it.(*openresponses.Message); ok && m.Text() == "hello" {
			t.Error("a prompt that was refused is in the conversation")
		}
	}
}

// Beside a held call may wait one that was cut off, or one of a tool that is
// gone. A prompt goes past them all: each has its own answer and none runs.
func TestAPromptPastAHeldCallBesideAnother(t *testing.T) {
	t.Parallel()
	peers := daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "scripted"}})
	for _, tc := range []struct {
		name string
		now  extension.Extension
		// cutOff has the process end as it ran the asked call.
		cutOff bool
		want   string
	}{
		{name: "cut off", now: wasTool("task"), cutOff: true, want: abortedOutput},
		{name: "of a removed tool", now: peers, want: `Error: unknown tool "task"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := agentsession.NewMemoryStore()
			o := Options{
				Model: "scripted", Dir: t.TempDir(), UserDir: t.TempDir(), Store: store,
				Policy:     &policy.Settings{Builtin: true, Fallback: "ask", Mode: policy.ModeAcceptEdits},
				Extensions: []extension.Extension{coding.New(0), wasTool("task")},
				Streamer:   &together{calls: [][2]string{heldWrite, {"task", `{"input":"ask"}`}}},
			}
			first, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			end, err := first.Prompt(ctx, openresponses.UserText("go"))
			if err != nil || len(end.Pending) != 2 {
				t.Fatalf("prompt: %+v, %v; want both calls waiting", end, err)
			}
			id := first.ID()
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.cutOff {
				rec, err := store.Open(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range rec.Entries() {
					item, ok := e.(*agentsession.ItemEntry)
					if !ok {
						continue
					}
					if call, ok := item.Item.(*openresponses.FunctionCall); ok && call.Name == "task" {
						if _, err := store.Append(ctx, id, agentsession.NewDispatch(call.CallID, item.ID).WithIdempotencyKey("k")); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			model := &oldTaskSeen{}
			o.Streamer, o.Extensions = model, []extension.Extension{coding.New(0), tc.now}
			s, err := Resume(ctx, o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if end, err := s.Prompt(ctx, openresponses.UserText("hello")); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("prompt: %+v, %v; want done", end, err)
			}
			outs := waitedOutputs(s)
			if outs["task"] != tc.want || outs["write"] != passedOverOutput || fileExists(filepath.Join(o.Dir, "a.txt")) {
				t.Errorf("a.txt written: %v; the model reads %q, want of the task %q", fileExists(filepath.Join(o.Dir, "a.txt")), outs, tc.want)
			}
		})
	}
}
