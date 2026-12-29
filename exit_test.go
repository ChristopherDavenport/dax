package dax

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentconsole/client"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// Each way a run ends has its own exit status, so a harness that reads
// $? knows what happened (#138): 0 done, 1 an error, and one each for
// stopped, input required and aborted.
func TestExitStatusOfARunsEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason agentturn.Reason
		want   int
	}{
		{agentturn.ReasonDone, 0},
		{agentturn.ReasonError, 1},
		{agentturn.ReasonStopped, exitStopped},
		{agentturn.ReasonInputRequired, exitInputRequired},
		{agentturn.ReasonAborted, exitAborted},
	} {
		if got := exitStatus(&agentturn.RunEnd{Reason: tc.reason}); got != tc.want {
			t.Errorf("%s: exit %d, want %d", tc.reason, got, tc.want)
		}
	}
	// A stop the provider made has its own (#206).
	ends := []*agentturn.RunEnd{{Reason: agentturn.ReasonError}, {Reason: agentturn.ReasonStopped}, {Reason: agentturn.ReasonInputRequired}, {Reason: agentturn.ReasonAborted},
		{Reason: agentturn.ReasonStopped, Cause: agentturn.StopContentFilter}, {Reason: agentturn.ReasonStopped, Cause: agentturn.StopMaxOutputTokens}}
	seen := map[int]string{}
	for _, e := range ends {
		s, r := exitStatus(e), endReason(e)
		if other, ok := seen[s]; ok {
			t.Errorf("%s and %s both exit %d", r, other, s)
		}
		seen[s] = r
	}
}

// sessionOver is a recorded session for -p over streamer.
func sessionOver(t *testing.T, streamer openresponses.Streamer) (*agent.Session, string) {
	t.Helper()
	base := t.TempDir()
	o := agent.Options{
		Model: "scripted", Streamer: streamer, Dir: filepath.Join(base, "project"), Root: filepath.Join(base, "sessions"),
		UserDir:    filepath.Join(base, "user"),
		Extensions: []extension.Extension{coding.New(0), peerTools()},
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess, o.Root
}

// runEndOf is the last run end on the session's record.
func runEndOf(t *testing.T, sess *agent.Session) *agentsession.RunEntry {
	t.Helper()
	r, err := client.RecordOf(sess.Recorder())
	if err != nil {
		t.Fatal(err)
	}
	rec, err := r.Read(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var end *agentsession.RunEntry
	for _, e := range rec.Path(rec.Leaf()) {
		if r, ok := e.(*agentsession.RunEntry); ok && r.IsEnd() {
			end = r
		}
	}
	if end == nil {
		t.Fatal("no run end on the record")
	}
	return end
}

// outlasted runs try, a run of -p on a session of its own that its --timeout is
// to end, under a longer timeout each time until the run got as far as the test
// needs before it was over: a slow machine takes longer to get there, and no
// other pays for it.
func outlasted(t *testing.T, try func(timeout time.Duration) (gotThere bool)) {
	t.Helper()
	for timeout := 250 * time.Millisecond; timeout <= patience; timeout *= 4 {
		if try(timeout) {
			return
		}
	}
	t.Fatal("the run never got there within its --timeout")
}

// overPrint runs -p to its end, which its --timeout bounds.
func overPrint(t *testing.T, f *printFront, sess *agent.Session) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f.run(t.Context(), sess, sess) }()
	select {
	case err := <-done:
		return err
	case <-time.After(f.info.Timeout + patience):
		t.Fatal("--timeout did not end -p")
		return nil
	}
}

// told says whether sess has told of an event that is one.
func told(sess *agent.Session, is func(agentturn.Event) bool) (yes *atomic.Bool) {
	yes = new(atomic.Bool)
	sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if is(ev) {
			yes.Store(true)
		}
		return nil
	})
	return yes
}

// atWork says that a run is going, its first turn begun.
func atWork(ev agentturn.Event) bool { _, ok := ev.(*agentturn.TurnStart); return ok }

// --timeout ends the run aborted, its cause the timeout, on the record
// and in the exit status; a run that finishes in time exits 0.
func TestPrintTimeoutAbortsTheRunWithItsCause(t *testing.T) {
	t.Parallel()
	outlasted(t, func(timeout time.Duration) bool { return abortsWithItsCause(t, timeout) })

	done, _ := sessionOver(t, &steps{})
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Timeout: time.Minute}, in: bufio.NewScanner(strings.NewReader(""))}
	if err := f.run(t.Context(), done, done); err != nil {
		t.Errorf("a run done in time: %v, want exit 0", err)
	}
}

func abortsWithItsCause(t *testing.T, timeout time.Duration) (going bool) {
	g := &gated{steps: &steps{}, release: make(chan struct{})}
	t.Cleanup(g.let)
	sess, _ := sessionOver(t, g)
	started := told(sess, atWork)
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Timeout: timeout}, in: bufio.NewScanner(strings.NewReader(""))}
	err := overPrint(t, f, sess)
	if !started.Load() {
		return false
	}
	var ended *runEnded
	if !errors.As(err, &ended) || ended.status != exitAborted {
		t.Fatalf("run: %v, want the aborted exit status %d", err, exitAborted)
	}
	// The record names an aborted run interrupted (agentsession's word).
	if end := runEndOf(t, sess); end.Reason != agentsession.ReasonInterrupted || !strings.Contains(end.Ref, "timeout") {
		t.Errorf("the record ends %q with %q, want aborted with the timeout", end.Reason, end.Ref)
	}
	return true
}

// --result writes the run's end and usage as JSON, matching the record,
// and the run then exits 0 however it ended, for a harness that counts
// any other status as its own failure.
func TestPrintResultMatchesTheRecord(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "result.json")
	outlasted(t, func(timeout time.Duration) bool { return resultMatches(t, path, timeout) })

	finished, _ := sessionOver(t, &steps{})
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Result: path}, in: bufio.NewScanner(strings.NewReader(""))}
	if err := f.run(t.Context(), finished, finished); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var got runResult
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Reason != string(agentturn.ReasonDone) || got.Exit != 0 || got.Usage.ModelCalls == 0 {
		t.Errorf("result %s, want done, exit 0 and the model calls counted", data)
	}
}

func resultMatches(t *testing.T, path string, timeout time.Duration) (going bool) {
	g := &gated{steps: &steps{}, release: make(chan struct{})}
	t.Cleanup(g.let)
	sess, _ := sessionOver(t, g)
	started := told(sess, atWork)
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Timeout: timeout, Result: path}, in: bufio.NewScanner(strings.NewReader(""))}
	err := overPrint(t, f, sess)
	if !started.Load() {
		return false
	}
	if err != nil {
		t.Fatalf("run with --result: %v, want exit 0", err)
	}
	var got runResult
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	end := runEndOf(t, sess)
	// The run's end as agentturn says it, the record's interrupted.
	if got.Session != sess.ID() || got.Reason != string(agentturn.ReasonAborted) || end.Reason != agentsession.ReasonInterrupted || got.Error != end.Ref || got.Exit != exitAborted || !strings.Contains(got.Error, "timeout") {
		t.Errorf("result %s, want session %s, aborted as the record's %s with %q, exit %d", data, sess.ID(), end.Reason, end.Ref, exitAborted)
	}
	return true
}

// --timeout, --result, --trajectory and --snapshot are -p's.
func TestTimeoutAndResultGoWithPrint(t *testing.T) {
	t.Parallel()
	for _, flag := range [][]string{{"--timeout", "1m"}, {"--result", "r.json"}, {"--trajectory", "t.json"}, {"--snapshot=false"}} {
		err := run(t.Context(), append(flag, "--sessions", ""), program{name: "dax", version: "test"})
		name, _, _ := strings.Cut(flag[0], "=")
		if err == nil || !strings.Contains(err.Error(), name+" goes with -p") {
			t.Errorf("%v without -p: %v", flag, err)
		}
	}
}

// sharedSession is a recorded session for -p in a store root of the
// caller's, with the sub-agents on.
func sharedSession(t *testing.T, root string, streamer openresponses.Streamer) *agent.Session {
	t.Helper()
	base := t.TempDir()
	o := agent.Options{
		Model: "scripted", Streamer: streamer, Dir: filepath.Join(base, "project"), Root: root,
		UserDir:    filepath.Join(base, "user"),
		Extensions: []extension.Extension{coding.New(0), peerTools()},
		Policy:     &policy.Settings{Builtin: true, Fallback: "allow"},
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// -p says which session it records, on standard error before the run,
// and --trajectory writes that session as ATIF with a delegated child
// embedded: two runs sharing one store each find their own (#140).
func TestPrintNamesItsSessionAndWritesItsTrajectory(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "sessions")
	for i := range 2 {
		m := &steps{parent: askPeer("say hi")}
		sess := sharedSession(t, root, m)
		path := filepath.Join(t.TempDir(), "trajectory.json")
		var stderr strings.Builder
		f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Trajectory: path}, in: bufio.NewScanner(strings.NewReader("")), stderr: &stderr}
		if err := f.run(t.Context(), sess, sess); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if want := "session: " + sess.ID() + "\n"; !strings.Contains(stderr.String(), want) {
			t.Errorf("run %d: standard error %q lacks %q", i, stderr.String(), want)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			SessionID string `json:"session_id"`
			Subagents []struct {
				SessionID string `json:"session_id"`
				Steps     []any  `json:"steps"`
			} `json:"subagent_trajectories"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.SessionID != sess.ID() {
			t.Errorf("run %d: the trajectory is session %q, want %q", i, doc.SessionID, sess.ID())
		}
		if len(doc.Subagents) != 1 || doc.Subagents[0].SessionID == "" || doc.Subagents[0].SessionID == sess.ID() || len(doc.Subagents[0].Steps) == 0 {
			t.Errorf("run %d: the trajectory does not embed the task's session:\n%s", i, data)
		}
	}
}

// --timeout bounds a run that waits on standard input for an answer: a
// harness that leaves stdin open does not hang past the deadline (#138).
func TestPrintTimeoutEndsAWaitOnStdin(t *testing.T) {
	t.Parallel()
	outlasted(t, func(timeout time.Duration) bool {
		sess, _ := sessionOver(t, &steps{parent: [][2]string{{"bash", `{"command":"touch ASKED"}`}}})
		pr, pw := io.Pipe()
		t.Cleanup(func() { pw.Close() })
		asks := told(sess, func(ev agentturn.Event) bool {
			end, ok := ev.(*agentturn.RunEnd)
			return ok && end.Reason == agentturn.ReasonInputRequired
		})
		f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Timeout: timeout}, in: bufio.NewScanner(pr)}
		err := overPrint(t, f, sess)
		if !asks.Load() {
			return false
		}
		var ended *runEnded
		if !errors.As(err, &ended) || ended.status != exitAborted {
			t.Errorf("run: %v, want aborted", err)
		}
		return true
	})
}

// A trajectory that cannot be written is said, and is not the run's failure:
// -p exits as the run ended, and its result is written.
func TestAnUnwritableTrajectoryIsNotTheRunsFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, result := range []string{"", filepath.Join(dir, "result.json")} {
		sess, _ := sessionOver(t, &steps{})
		var stderr strings.Builder
		// A directory is in the file's place.
		f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Trajectory: dir, Result: result}, in: bufio.NewScanner(strings.NewReader("")), stderr: &stderr}
		if err := f.run(t.Context(), sess, sess); err != nil {
			t.Errorf("run: %v, want exit 0", err)
		}
		if !strings.Contains(stderr.String(), "dax: trajectory: ") {
			t.Errorf("standard error does not say it was not written: %q", stderr.String())
		}
		if result == "" {
			continue
		}
		if _, err := os.Stat(result); err != nil {
			t.Errorf("no result: %v", err)
		}
	}
}

// --timeout that runs out while -p waits for what its run left at work, the
// run itself done, ends -p aborted: the work is cut.
func TestPrintTimeoutWhileATaskGoesOn(t *testing.T) {
	t.Parallel()
	outlasted(t, func(timeout time.Duration) bool {
		model := &flow{steps: []flowStep{{name: "slow", args: `{}`}}}
		a := agentturn.New(agentturn.Config{Model: model, Tasks: true, Tools: []agenttool.Tool{
			agenttool.New("slow", "d", func(context.Context, agenttool.NoArgs) (agenttool.Result, error) {
				res := agenttool.Text("it runs as a task")
				res.Task = endless{}
				return res, nil
			}),
		}})
		var done atomic.Bool
		a.Subscribe(func(_ context.Context, ev agentturn.Event) error {
			if e, ok := ev.(*agentturn.RunEnd); ok && e.Reason == agentturn.ReasonDone {
				done.Store(true)
			}
			return nil
		})
		path := filepath.Join(t.TempDir(), "result.json")
		for _, result := range []string{"", path} {
			f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Timeout: timeout, Result: result}, in: bufio.NewScanner(strings.NewReader("")), stderr: io.Discard}
			err := f.run(t.Context(), bareControl{a, a}, bareControls{})
			if !done.Load() {
				return false
			}
			var ended *runEnded
			if result == "" && (!errors.As(err, &ended) || ended.status != exitAborted) {
				t.Errorf("run: %v, want exit %d", err, exitAborted)
			}
		}
		var got runResult
		if data, err := os.ReadFile(path); err != nil || json.Unmarshal(data, &got) != nil || got.Exit != exitAborted || !strings.Contains(got.Error, "timeout") {
			t.Errorf("result %+v (%v), want aborted by the timeout", got, err)
		}
		return true
	})
}

// endless is a task that never ends.
type endless struct{}

func (endless) ID() string                   { return "endless-1" }
func (endless) Done() <-chan struct{}        { return nil }
func (endless) Cancel(context.Context) error { return nil }
func (endless) State(context.Context) (agenttool.TaskState, error) {
	return agenttool.TaskState{ID: "endless-1", Status: agenttool.TaskWorking}, nil
}

// bareControls are a session's controls that say nothing.
type bareControls struct{ agent.Controls }

func (bareControls) Info() agent.Info { return agent.Info{} }
