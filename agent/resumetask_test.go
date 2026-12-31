package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// jobBoard is a job service that outlives the dax that started its
// jobs, as a remote server does: its tool, job, hands back a task of the
// board's own, which the agent does not run and so leaves running when
// the session closes, and finds a job again on resume by its task id.
type jobBoard struct {
	mu   sync.Mutex
	jobs map[string]chan struct{}
}

type jobArgs struct {
	ID string `json:"id" desc:"the job's id"`
}

// jobTask is a job of the board: working until finished, then completed
// with the text "job-<id>-finished".
type jobTask struct {
	id   string
	done chan struct{}
}

func (j jobTask) ID() string { return j.id }
func (j jobTask) State(context.Context) (agenttool.TaskState, error) {
	select {
	case <-j.done:
		res := agenttool.Text("job-" + j.id + "-finished")
		return agenttool.TaskState{ID: j.id, Status: agenttool.TaskCompleted, Result: &res}, nil
	default:
		return agenttool.TaskState{ID: j.id, Status: agenttool.TaskWorking}, nil
	}
}
func (j jobTask) Done() <-chan struct{}        { return j.done }
func (j jobTask) Cancel(context.Context) error { return nil }

// ext adds job through its kit, so the tool runs where the session does
// and its task is the session's to hold as the board made it: the task of
// a tool of Tools reaches the session over MCP, as the server's.
func (b *jobBoard) ext() extension.Extension {
	return kitTool("jobs", b.job())
}

// kitTool is an extension of one tool that its kit adds, which runs in the
// session and not on the server of the extensions' Tools.
func kitTool(name string, tl agenttool.Tool) extension.Extension {
	return extension.Extension{Name: name, Owns: []string{tl.Name()}, Kit: func(extension.Env) ([]agentkit.Option, error) {
		return []agentkit.Option{agentkit.WithTools(tl)}, nil
	}}
}

// job is the board's tool, job, with opts added to its own options.
func (b *jobBoard) job(opts ...agenttool.Option) agenttool.Tool {
	own := []agenttool.Option{agenttool.WithTaskResumer(func(_ context.Context, started agenttool.Background) (agenttool.Task, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		done, ok := b.jobs[started.ID]
		if !ok {
			return nil, agenttool.ErrTaskLost
		}
		return jobTask{id: started.ID, done: done}, nil
	})}
	return agenttool.New("job", "Start a job.", func(_ context.Context, in jobArgs) (agenttool.Result, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		done := make(chan struct{})
		b.jobs[in.ID] = done
		res := agenttool.Text("job " + in.ID + " queued")
		res.Task = jobTask{id: in.ID, done: done}
		return res, nil
	}, append(own, opts...)...)
}

func (b *jobBoard) finish(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	close(b.jobs[id])
}

func (b *jobBoard) forget(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.jobs, id)
}

// listener is a scripted model that keeps every user text it is sent.
type listener struct {
	scripted
	mu    sync.Mutex
	texts []string
}

func (m *listener) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	for _, it := range sentInput(req) {
		if msg, ok := it.(*openresponses.Message); ok && msg.Role == openresponses.RoleUser {
			m.texts = append(m.texts, msg.Text())
		}
	}
	m.mu.Unlock()
	return m.scripted.CreateStream(ctx, req, sink)
}

func (m *listener) heard(text string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.texts {
		if strings.Contains(t, text) {
			return true
		}
	}
	return false
}

// taskRecords are the session's task records by call: the last of
// each.
func taskRecords(t *testing.T, s *Session) map[string]agenttool.Background {
	t.Helper()
	out := map[string]agenttool.Background{}
	recs, calls := backgroundEntries(t, s)
	for i, r := range recs {
		if r.Kind == agenttool.BackgroundKindTask {
			out[calls[i]] = r
		}
	}
	return out
}

// A resumed session hands each task its record leaves open to the
// call's tool, through the execution plane (agenttool RFC 0002, Replay
// and resume). A task the tool finds again goes on: its end is recorded
// beside its call and delivered as the call's late result, which starts
// a run. A task the tool cannot find is lost: its ended record says so,
// and its late result, failed, waits queued for the next run, which
// takes it with the found one's.
func TestAResumeHandsEachOpenTaskToItsTool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	board := &jobBoard{jobs: map[string]chan struct{}{}}
	model := &listener{scripted: scripted{calls: [][2]string{{"job", `{"id":"found"}`}, {"job", `{"id":"gone"}`}}}}
	o := options(t, model)
	o.Extensions = append(o.Extensions, board.ext())
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "start the jobs", nil); err != nil {
		t.Fatal(err)
	}
	calls := map[string]string{}
	for call, r := range taskRecords(t, s) {
		if r.Phase != agenttool.BackgroundStarted {
			t.Fatalf("before the close: %s's last record is %+v", call, r)
		}
		calls[r.ID] = call
	}
	if len(calls) != 2 {
		t.Fatalf("started tasks = %v, want found and gone", calls)
	}
	id := s.ID()
	// The board's jobs are not the agent's: the close leaves them
	// running and their records open.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	board.forget("gone")

	model.calls = nil
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	waitCond(t, "the lost task's ended record", func() bool {
		return taskRecords(t, r)[calls["gone"]].Phase == agenttool.BackgroundEnded
	})
	if got := taskRecords(t, r)[calls["gone"]]; !strings.HasPrefix(got.Reason, "lost") {
		t.Errorf("the lost task's ended record = %+v, want lost", got)
	}
	if got := taskRecords(t, r)[calls["found"]]; got.Phase != agenttool.BackgroundStarted {
		t.Errorf("the found task's last record = %+v before it ended, want its started one", got)
	}
	waitCond(t, "the lost task's late result queued", func() bool { return r.State().Steering+r.State().FollowUps > 0 })
	if model.heard("job-found-finished") || model.heard("gone") {
		t.Fatal("a run started before the found task ended")
	}

	board.finish("found")
	waitCond(t, "the found task's late result taken by a run", func() bool {
		return model.heard("job-found-finished") && idle(r)
	})
	if got := taskRecords(t, r)[calls["found"]]; got.Phase != agenttool.BackgroundEnded || got.Reason != string(agenttool.TaskCompleted) {
		t.Errorf("the found task's ended record = %+v, want completed", got)
	}
	if !model.heard(calls["gone"]) {
		t.Errorf("the lost task's late result never reached the model: %q", model.texts)
	}
}

// A task of an agent's session that cannot be looked for on a resume, its
// owner out of reach, is not lost: it stays open on the record, and the main
// agent is told of nothing.
func TestAnAgentsTaskThatCannotBeLookedForStaysOpen(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	board := &jobBoard{jobs: map[string]chan struct{}{}}
	model := &scripted{calls: [][2]string{{"job", `{"id":"far"}`}}}
	o := options(t, model)
	base := slices.Clone(o.Extensions)
	o.Extensions = append(o.Extensions, board.ext())
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "start the job", nil); err != nil {
		t.Fatal(err)
	}
	// Its record stands in for an agent's, which takes up in the same way.
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	model.calls = nil
	away := agenttool.WithTaskResumer(func(context.Context, agenttool.Background) (agenttool.Task, error) {
		return nil, errors.New("connection lost")
	})
	o.Extensions = append(base, kitTool("jobs", board.job(away)))
	r, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	child, err := r.peek(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var lost []string
	r.takeUpChild(ctx, child, func(string) bool { return true }, func(_ session.OpenTask, why string) {
		lost = append(lost, why)
	})
	if len(lost) != 0 {
		t.Errorf("told as lost: %q", lost)
	}
	if child, err = r.peek(ctx, id); err != nil {
		t.Fatal(err)
	}
	open, err := session.OpenTasks(child)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 {
		t.Errorf("open tasks on the record = %+v, want the one that could not be looked for", open)
	}
}
