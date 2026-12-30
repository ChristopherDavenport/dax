package dax

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/agentturn/front/control"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/policy"
)

// cutServe is what a dax serve killed in the middle of alice's run in c1 leaves,
// a command under way: the project, the sessions, c1's own among them, and the
// conversations.
func cutServe(t *testing.T) (project, sessions, session, dir string) {
	t.Helper()
	rig := startRig(t, &steps{parent: [][2]string{{"bash", `{"command":"touch started; while [ ! -e go ]; do sleep 0.01; done"}`}}}, policy.Rules{Allow: []string{"bash"}}, nil, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	alice := s.client(aliceToken)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_, _ = alice.SendMessage(context.WithoutCancel(t.Context()), &a2a.MessageSendParams{Message: say("c1", "start it")})
	}()
	waitUntil(t, "ran the command", func() bool { _, err := os.Stat(filepath.Join(rig.dir, "started")); return err == nil })
	session, err := s.peers.store.sessionOf("c1")
	must(t, err)
	// A copy, as nothing ends in it and nothing is closed.
	base := t.TempDir()
	sessions, dir = filepath.Join(base, "sessions"), filepath.Join(base, "a2a")
	for to, from := range map[string]string{sessions: rig.o.Root, dir: s.dir} {
		must(t, os.CopyFS(to, os.DirFS(from)))
	}
	must(t, os.Chmod(dir, 0o700))
	must(t, os.WriteFile(filepath.Join(rig.dir, "go"), nil, 0o644))
	<-sent
	return rig.dir, sessions, session, dir
}

// serveAgain serves what cutServe left with a model that keeps what it reads.
func serveAgain(t *testing.T, project, sessions, dir string) (*a2aServed, *flow) {
	t.Helper()
	model := &flow{}
	rig := startRig(t, &steps{}, policy.Rules{}, func(o *agent.Options) { o.Root, o.Dir, o.Streamer = sessions, project, model }, nil, false)
	return serveA2A(t, rig, false, dir), model
}

// tellAlice sends alice's text in c1 and returns what the model read then.
func tellAlice(t *testing.T, s *a2aServed, m *flow, text string) []string {
	t.Helper()
	if _, err := send(t, s.client(aliceToken), say("c1", text)); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.texts)
}

const readCut = "Error: this call was cut off with the process that made it, and the record does not show whether it ran"

// A dax serve that was killed while a caller's run went leaves the turn on the
// record alone. After a restart the conversation goes on from it: the model
// reads the message, the call and that it was cut off, and never that it did
// not run, also where the record lost the end that says it had started.
func TestAnA2AConversationGoesOnFromATurnAKillCut(t *testing.T) {
	t.Parallel()
	for name, lost := range map[string]int64{"the whole record": 0, "its end torn": 40, "its last entries lost": 400} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			project, sessions, session, dir := cutServe(t)
			log := filepath.Join(sessions, "sessions", session, "log")
			st, err := os.Stat(log)
			must(t, err)
			must(t, os.Truncate(log, st.Size()-lost))
			again, model := serveAgain(t, project, sessions, dir)
			tellAlice(t, again, model, "where were we")
			want := []string{"start it", readCut, "where were we", "done", "and now"}
			if got := tellAlice(t, again, model, "and now"); !slices.EqualFunc(got, want, strings.HasPrefix) {
				t.Errorf("the model reads %q, want %q", got, want)
			}
			if left, _ := os.ReadDir(filepath.Join(dir, "working")); len(left) != 0 {
				t.Errorf("%d conversations are marked at work, and none is", len(left))
			}
			// The cut call's output is the host's, not the record's, so these requests
			// are recorded without a hash; none is one the record contradicts.
			responses, _, err := agent.Verify(t.Context(), sessions, session)
			if err != nil || slices.ContainsFunc(responses.Failed, func(err error) bool { return !errors.Is(err, agentsession.ErrNoHash) }) {
				t.Errorf("the record does not verify: %+v, %v", responses, err)
			}
		})
	}
}

// A person who resumed the conversation's session holds it: their run is not
// taken for a cut one, nor written over. Once they let go of it, a serve started
// then takes the turn that was cut.
func TestASessionAPersonHoldsIsNotTakenAsCut(t *testing.T) {
	t.Parallel()
	project, sessions, session, dir := cutServe(t)
	theirs, err := cas.Open(sessions)
	must(t, err)
	defer theirs.Close()
	_, err = theirs.Open(t.Context(), session)
	must(t, err)
	marks := func() int { m, _ := os.ReadDir(filepath.Join(dir, "working")); return len(m) }

	held, _ := serveAgain(t, project, sessions, dir)
	if t2, err := held.peers.store.load("c1"); err != nil || len(t2.Transcript) != 0 || marks() != 1 {
		t.Errorf("held by a person: transcript %v, %d marks, %v; want it left alone", t2.Transcript, marks(), err)
	}
	held.close()
	held.rig.sess.Close()
	must(t, theirs.Release(session))
	free, model := serveAgain(t, project, sessions, dir)
	if got := tellAlice(t, free, model, "and now"); len(got) != 3 || got[0] != "start it" {
		t.Errorf("once free the model reads %q, want the cut turn first", got)
	}
}

// The whole session is what a cut turn is taken from, so one that holds a run of
// anyone else's, going or long over, is not taken: a person's who resumed it, or
// another caller's. That is said once, and the caller goes on without the turn.
func TestASessionSomeoneElseRanInIsNoCallers(t *testing.T) {
	t.Parallel()
	person := agentsession.Trigger{Kind: agentsession.TriggerHuman}
	alice := agentsession.Trigger{Kind: agentturn.TriggerA2A, Ref: "alice"}
	for name, c := range map[string]struct {
		runs  []agentsession.Trigger // after alice's own, the last left open
		taken bool
	}{
		"a person's run was cut":        {runs: []agentsession.Trigger{person}},
		"a person's run ended before":   {runs: []agentsession.Trigger{person, alice}},
		"another caller's ended before": {runs: []agentsession.Trigger{{Kind: agentturn.TriggerA2A, Ref: "bob"}, alice}},
		"one of a kind nobody knows":    {runs: []agentsession.Trigger{{Kind: "control", Ref: "ci"}, alice}},
		"one with no trigger":           {runs: []agentsession.Trigger{{}, alice}},
		"alice's own and what followed": {runs: []agentsession.Trigger{alice, {Kind: agentturn.TriggerCallee, Ref: "call_1"}}, taken: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			project, sessions, session, dir := cutServe(t)
			store, err := cas.Open(sessions)
			must(t, err)
			sess, err := store.Open(t.Context(), session)
			must(t, err)
			for i, by := range c.runs {
				end, err := sess.EndRun(agentsession.ReasonError, "")
				must(t, err)
				_, err = store.Append(t.Context(), session, end)
				must(t, err)
				start := agentsession.NewRunStart(fmt.Sprintf("run-%d", i), "input", "")
				if by.Kind != "" {
					start.Trigger = &by
				}
				_, err = store.Append(t.Context(), session, start)
				must(t, err)
				sess, err = store.Open(t.Context(), session)
				must(t, err)
			}
			must(t, store.Close())
			again, model := serveAgain(t, project, sessions, dir)
			got := tellAlice(t, again, model, "and now")
			if taken := len(got) > 1 && got[0] == "start it"; taken != c.taken || !c.taken && !slices.Equal(got, []string{"and now"}) {
				t.Errorf("the model reads %q; want the session taken: %v", got, c.taken)
			}
			if left, _ := os.ReadDir(filepath.Join(dir, "working")); len(left) != 0 {
				t.Errorf("%d conversations are still marked at work", len(left))
			}
		})
	}
}

// A conversation whose session was deleted has no turn to go on from: that is
// said once, and not at every start.
func TestADeletedSessionIsSaidOnce(t *testing.T) {
	t.Parallel()
	rig := startRig(t, &steps{}, policy.Rules{}, nil, nil, false)
	s, err := openA2AStore(filepath.Join(t.TempDir(), "a2a"))
	must(t, err)
	defer s.close()
	must(t, s.setSession("c1", agentsession.NewSessionID()))
	must(t, s.mark("c1"))
	// A serve told to stop as it starts reads no more, and leaves the mark.
	stopped, stop := context.WithCancel(t.Context())
	stop()
	s.takeCuts(stopped, rig.sess.Recorder(), func(err error) { t.Errorf("stopped, and said %v", err) })
	for _, want := range []int{1, 0} {
		said := 0
		s.takeCuts(t.Context(), rig.sess.Recorder(), func(err error) {
			said++
			if !errors.Is(err, agentsession.ErrNoSession) {
				t.Errorf("said %v, want that there is no such session", err)
			}
		})
		if said != want {
			t.Errorf("said %d times, want %d", said, want)
		}
	}
}

// A conversation is marked only while a run of its own goes, one that a parked
// agent's answer starts among them; a message that is refused, or asks for an
// answer again, leaves no mark.
func TestOnlyAConversationAtWorkIsMarked(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch started; while [ ! -e go ]; do sleep 0.01; done"}`}}}, policy.Rules{}, true)
	marked := func() bool { _, err := os.Stat(s.peers.store.workingFile("c1")); return err == nil }
	alice := s.client(aliceToken)
	task, err := send(t, alice, say("c1", "make it"))
	must(t, err)
	esc, _ := task.Status.Message.Metadata[fronta2a.MetaEscalatedCalls].([]any)
	if len(esc) != 1 || marked() {
		t.Fatalf("escalated calls %v, marked %v; want one, and no mark while it waits", esc, marked())
	}
	again, err := send(t, alice, a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.TextPart{Text: "what?"}))
	if err != nil || again.Status.State != a2a.TaskStateInputRequired || marked() {
		t.Errorf("an answer that does not fit: %+v, %v, marked %v; want the question again and no mark", again, err, marked())
	}
	answered := make(chan error, 1)
	go func() {
		yes := fronta2a.ApprovalPart(fronta2a.Approval{CallID: esc[0].(map[string]any)["call_id"].(string), Approve: true})
		_, err := alice.SendMessage(t.Context(), &a2a.MessageSendParams{Message: a2a.NewMessageForTask(a2a.MessageRoleUser, task, yes)})
		answered <- err
	}()
	waitUntil(t, "ran the command", func() bool { _, err := os.Stat(filepath.Join(s.rig.dir, "started")); return err == nil })
	if !marked() {
		t.Error("no mark while the command runs")
	}
	must(t, os.WriteFile(filepath.Join(s.rig.dir, "go"), nil, 0o644))
	must(t, <-answered)
	if marked() {
		t.Error("marked once its run is over")
	}
}

// The tokens of a serve that is a process: one from the environment has 32
// bytes at least.
const (
	longServe = serveTok + "-0123456789"
	longAlice = aliceToken + "-0123456789"
)

// serveProcess starts dax serve --a2a as a process of its own, in dir under home,
// and returns it and its URL once it serves.
func serveProcess(t *testing.T, bin, dir, home, model string) (*exec.Cmd, string) {
	t.Helper()
	cmd := exec.Command(bin, "serve", "--a2a", "--provider", "openresponses", "--base-url", model+"/v1", "--model", "m")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), runDaxEnv+"=1", serveTokenEnv+"="+longServe, a2aTokenEnv+"="+longAlice,
		"HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"))
	out, err := cmd.StdoutPipe()
	must(t, err)
	cmd.Stderr = cmd.Stdout
	must(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var said []string
	for lines := bufio.NewScanner(out); lines.Scan(); {
		said = append(said, lines.Text())
		if url, ok := strings.CutPrefix(lines.Text(), "serving at "); ok {
			go func() {
				for lines.Scan() {
				}
			}()
			return cmd, url
		}
	}
	t.Fatalf("dax serve did not serve: %q", said)
	return nil, ""
}

// A dax serve killed with kill -9 while a person is asked about a caller's call:
// the next one goes on from the turn, and the call neither ran nor runs.
func TestAKillWithAQuestionOpen(t *testing.T) {
	t.Parallel()
	bin, err := os.Executable()
	must(t, err)
	base := t.TempDir()
	dir, home := filepath.Join(base, "project"), filepath.Join(base, "home")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.MkdirAll(home, 0o700))
	model := func(a openresponses.Adapter) string {
		srv := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(a)))
		t.Cleanup(srv.Close)
		return srv.URL
	}

	first, url := serveProcess(t, bin, dir, home, model(&flow{steps: []flowStep{{name: "bash", args: `{"command":"touch ASKED"}`}}}))
	view, err := control.Dial(t.Context(), url+controlPrefix, control.WithHTTPClient(bearerClient(t, url, longServe)))
	must(t, err)
	asked := make(chan string, 1)
	defer view.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			select {
			case asked <- q.Elicitation.Message:
			default:
			}
		}
		return nil
	})()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_, _ = (&a2aServed{t: t, url: url}).client(longAlice).SendMessage(t.Context(), &a2a.MessageSendParams{Message: say("c1", "start it")})
	}()
	select {
	case <-asked:
	case <-time.After(patience):
		t.Fatal("nobody was asked")
	}
	must(t, first.Process.Kill())
	_ = first.Wait()
	<-sent

	next := &flow{}
	_, url = serveProcess(t, bin, dir, home, model(next))
	if _, err := send(t, (&a2aServed{t: t, url: url}).client(longAlice), say("c1", "where were we")); err != nil {
		t.Fatal(err)
	}
	next.mu.Lock()
	defer next.mu.Unlock()
	if want := []string{"start it", readCut, "where were we"}; !slices.EqualFunc(next.texts, want, strings.HasPrefix) {
		t.Errorf("the model reads %q, want %q", next.texts, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "ASKED")); err == nil {
		t.Error("the call ran, and nobody allowed it")
	}
}
