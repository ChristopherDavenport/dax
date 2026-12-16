package a2a_test

// A configured peer's further answer while its task is held: the report
// the main agent reads names the peer as the user's config does.

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// reporting is an agent that answers and holds its task, answers again,
// held still, once report is closed, and completes once finish is.
type reporting struct{ report, finish chan struct{} }

func (r reporting) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	answer := func(text string) error {
		if err := q.Write(ctx, a2a.NewArtifactEvent(reqCtx, a2a.TextPart{Text: text})); err != nil {
			return err
		}
		held := a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: "held"})
		held.SetMeta(fronta2a.MetaHeld, map[string]any{"tasks": float64(1)})
		return q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, held))
	}
	wait := func(c <-chan struct{}) {
		select {
		case <-c:
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
	if err := q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, nil)); err != nil {
		return err
	}
	if err := answer("so far"); err != nil {
		return err
	}
	wait(r.report)
	if err := answer("CHECK-OK"); err != nil {
		return err
	}
	wait(r.finish)
	done := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCompleted, nil)
	done.Final = true
	return q.Write(ctx, done)
}

func (reporting) Cancel(context.Context, *a2asrv.RequestContext, eventqueue.Queue) error { return nil }

// The card of a configured peer names its agent as it likes: the report
// names the peer by its configured name.
func TestAConfiguredPeersReportNamesItAsConfigured(t *testing.T) {
	r := reporting{report: make(chan struct{}), finish: make(chan struct{})}
	report, finish := sync.OnceFunc(func() { close(r.report) }), sync.OnceFunc(func() { close(r.finish) })
	up := serve(t, r) // its card's name is "Card Name"
	// Before the server closes, which waits for its requests.
	t.Cleanup(func() { report(); finish() })

	model := &procScript{calls: [][2]string{{daxa2a.SendTool, `{"peer":"painter","input":"go"}`}}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
	o.Extensions = []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
		Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second}), tasks.New()}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	if out := outputs(end); len(out) != 1 || !strings.Contains(out[0], "so far") || !strings.Contains(out[0], "is still working") {
		t.Fatalf("outputs %q, want the peer's answer so far and that it is still working", out)
	}
	if err := sess.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	report()
	waitUntil(t, "the report to reach the main agent", func() bool { return len(model.reported()) > 0 })
	got := model.reported()[0]
	for _, want := range []string{`[Event from tool "peer_send"`, `a further answer of the agent "painter", on its task "`, "CHECK-OK"} {
		if !strings.Contains(got, want) {
			t.Errorf("the report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Card Name") {
		t.Errorf("the report names the peer as its card does:\n%s", got)
	}
	finish()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
}
