package a2a_test

// A configured peer's further answer while its task is held: the report
// the main agent reads names the peer as the user's config does.

import (
	"context"
	"fmt"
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

// reporting is an agent that answers "so far" and holds its task, answers
// with each text it is sent, held still, and completes once the channel
// is closed.
type reporting chan string

func (r reporting) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	if err := q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, nil)); err != nil {
		return err
	}
	for text, ok := "so far", true; ok; {
		if err := q.Write(ctx, a2a.NewArtifactEvent(reqCtx, a2a.TextPart{Text: text})); err != nil {
			return err
		}
		held := a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: "held"})
		held.SetMeta(fronta2a.MetaHeld, map[string]any{"tasks": float64(1)})
		if err := q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, held)); err != nil {
			return err
		}
		select {
		case text, ok = <-r:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	done := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCompleted, nil)
	done.Final = true
	return q.Write(ctx, done)
}

func (reporting) Cancel(context.Context, *a2asrv.RequestContext, eventqueue.Queue) error { return nil }

// held is a session whose main agent has sent the configured peer
// "painter", a reporting agent whose card has another name, a message and
// has its answer so far. finish completes the peer's task.
func held(t *testing.T) (ctx context.Context, sess *agent.Session, model *procScript, r reporting, finish func()) {
	t.Helper()
	r = make(reporting, 64)
	finish = sync.OnceFunc(func() { close(r) })
	up := serve(t, r) // its card's name is "Card Name"
	t.Cleanup(finish) // before the server closes, which waits for its requests

	model = &procScript{calls: [][2]string{{daxa2a.SendTool, `{"peer":"painter","input":"go"}`}}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
	o.Extensions = []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
		Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second}), tasks.New()}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	if out := outputs(end); len(out) != 1 || !strings.Contains(out[0], "is running as task") {
		t.Fatalf("outputs %q, want the message sent", out)
	}
	heard(t, ctx, sess)
	if !strings.Contains(model.mainText(), firstSaid("so far")) {
		t.Fatalf("the answer so far did not come as a report:\n%s", model.mainText())
	}
	return ctx, sess, model, r, finish
}

// The card of a configured peer names its agent as it likes: the report
// names the peer by its configured name.
func TestAConfiguredPeersReportNamesItAsConfigured(t *testing.T) {
	t.Skip("an agent's messages and early artifacts are not watched yet")
	ctx, sess, model, r, finish := held(t)
	r <- "CHECK-OK"
	waitUntil(t, "the report to reach the main agent", func() bool { return len(model.reported()) > 0 })
	got := model.reported()[0]
	for _, want := range []string{`[Event from the peer "painter", task "`, `", at `, "CHECK-OK"} {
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

// A configured peer's call passes on 32 reports, the answer so far among them, the last saying it is
// that, and the answers after them come with the task's result.
func TestAConfiguredPeersLaterAnswersComeWithItsResult(t *testing.T) {
	t.Skip("an agent's messages and early artifacts are not watched yet")
	// The answer so far is the call's first.
	const reports = 31
	ctx, sess, model, r, finish := held(t)
	answer := func(n int) string { return fmt.Sprintf("answer-%02d.", n) }
	for n := 1; n <= reports; n++ {
		// One at a time: the inbox holds only so many.
		r <- answer(n)
		waitUntil(t, "report "+answer(n), func() bool { return len(model.reported()) >= n })
	}
	r <- answer(reports + 1)
	r <- answer(reports + 2)
	finish()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the task's result", func() bool { return strings.Contains(model.mainText(), answer(reports+2)) })

	got := model.reported()
	if len(got) != reports {
		t.Fatalf("%d reports, want %d", len(got), reports)
	}
	for i, text := range got {
		if !strings.Contains(text, answer(i+1)) {
			t.Errorf("report %d is not %s:\n%s", i+1, answer(i+1), text)
		}
		if last := strings.Contains(text, "this call's last report"); last != (i == reports-1) {
			t.Errorf("report %d says it is the last: %v", i+1, last)
		}
	}
	if text := model.mainText(); !strings.Contains(text, answer(reports+1)) {
		t.Errorf("%s is lost", answer(reports+1))
	}
}
