package agents

// Background sub-agents: task and fork take an optional
// `background: true`, which runs the call's sub-agent as a task
// (agenttool RFC 0002, experimental): the call returns at once with an id,
// and the harness, which owns the task, delivers the child's answer as
// the call's late result when it ends. The task tools (ext/tasks:
// tasks, task_output, task_cancel) list, read and cancel the
// children as they do any task; this extension offers no tool of its
// own for them: a second set of verbs for the same thing competed with
// them when a real model was given both.
//
// The model is offered one task and one fork with the extra
// argument (Env.WrapOwned): background false runs the child in the
// call; true runs the same child tool's call as the work of a task
// (agenttool.RunAsTaskFunc). Under a harness that takes no tasks the
// call runs in the foreground.
//
// What holds for a background child:
//   - at most maxBackground run at once; a start past it is refused, as
//     a ninth background process is, so a model cannot fan out without
//     bound;
//   - it ends with the session: the harness cancels the tasks it owns
//     at close (agentturn's CloseTasks) and delivers nothing;
//   - an abort of the parent's run cancels it (RFC 0002 draft 0.4), as
//     task_cancel does; the harness delivers the cancellation as the
//     call's late result;
//   - it asks as the foreground child does, through the call's elicitor
//     (RFC 0002, Questions): a front still attached answers; with none,
//     the question is answered as a cancel, the child stops with its
//     call pending, and its end says so and names the call.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

const (
	// maxBackground is the most background sub-agents that run at once.
	maxBackground = 4
	// keepEnded is how many ended background sub-agents the list keeps.
	keepEnded = 16
	// answerBytes is the most of a background child's answer delivered.
	answerBytes = 16 << 10
)

// backgroundArg is the property added to the tools' arguments.
const backgroundArg = "background"

const backgroundDesc = "true: return at once with a task id and go on; the sub-agent's answer is delivered to you as a message when it ends, so do not wait for it or poll. " +
	"At most 4 run at once; " + taskguide.ListTool + " lists them and " + taskguide.CancelTool + " stops one. It ends with the session."

// backgrounds is one session's background sub-agents.
type backgrounds struct {
	// facts is the claim of a call of either tool (model.go), set
	// before the tools are wrapped.
	facts func(context.Context, json.RawMessage) (agenttool.Facts, error)
	// depth is how deep the session lets sub-agents nest
	// (extension.Env.SubagentDepth), nil for no limit.
	depth func() int
	// modelDesc is task's model argument's description, which names the
	// session's entries (Options.modelDesc).
	modelDesc string

	mu   sync.Mutex
	jobs []*job
	next int
}

// job is one background sub-agent: its task, once started.
type job struct {
	id, name, call, task string
	started              time.Time
	t                    agenttool.Task
}

func newBackgrounds() *backgrounds { return &backgrounds{} }

// ended says j's task has ended, under mu.
func (j *job) ended() bool {
	if j.t == nil {
		return false
	}
	select {
	case <-j.t.Done():
		return true
	default:
		return false
	}
}

// running is the number of jobs that run, under mu.
func (b *backgrounds) running() int {
	n := 0
	for _, j := range b.jobs {
		if !j.ended() {
			n++
		}
	}
	return n
}

// moving is the background sub-agents still running, as
// extension.Env.InMotion takes them.
func (b *backgrounds) moving() []extension.Moving {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []extension.Moving
	for _, j := range b.jobs {
		if !j.ended() {
			out = append(out, extension.Moving{Kind: "sub-agent", ID: j.id, What: j.name + ": " + j.task, Started: j.started, State: "running", Task: true})
		}
	}
	return out
}

// reserve makes the job a call is about to start, or says why not.
func (b *backgrounds) reserve(name, callID, task string) (*job, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := b.running(); n >= maxBackground {
		return nil, fmt.Errorf("%d background sub-agents are running, the most there are; wait for one's answer, or stop one with %s", n, taskguide.CancelTool)
	}
	b.trim()
	b.next++
	j := &job{id: fmt.Sprintf("%s-%d", name, b.next), name: name, call: callID, task: task, started: time.Now()}
	b.jobs = append(b.jobs, j)
	return j, nil
}

// release forgets a job whose call did not start it.
func (b *backgrounds) release(j *job) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.jobs = slices.DeleteFunc(b.jobs, func(x *job) bool { return x == j })
}

// trim drops the oldest ended jobs past keepEnded, under mu.
func (b *backgrounds) trim() {
	ended := 0
	for _, j := range b.jobs {
		if j.ended() {
			ended++
		}
	}
	for ended > keepEnded {
		i := slices.IndexFunc(b.jobs, func(j *job) bool { return j.ended() })
		b.jobs = slices.Delete(b.jobs, i, i+1)
		ended--
	}
}

// result is the child's call result as the task's result: the late
// result the harness delivers. The header is dax's words.
func (j *job) result(res agenttool.Result, err error) (agenttool.Result, error) {
	return LateResult(j.name+" sub-agent", j.call, "run the task in the foreground", j.started, res, err), nil
}

// LateResult is the result of a call's work that ran as a task, as the
// model reads it when the harness delivers it: a header in dax's words
// saying what ran (what: "task sub-agent", or dax-a2a's "message to the
// peer staging, conversation main"), which call started it, how it ended
// and after how long, then the answer, cut. Work that stopped on a call
// nobody could approve says so, names the call, and says how to have it
// asked (foreground: "run the task in the foreground"). It is exported
// so that every tool with a background argument, dax-agents' task and
// fork and dax-a2a's peer_send, ends in one shape.
func LateResult(what, callID, foreground string, started time.Time, res agenttool.Result, err error) agenttool.Result {
	took := time.Since(started).Round(time.Second)
	var how, payload string
	// Whatever engine ran the child, a child agent or a peer: the error
	// names what it waits on in one shape (agentturn.InputRequired).
	var ire agentturn.InputRequired
	switch {
	case errors.As(err, &ire):
		how = "stopped: it needs approval for a call, and nobody answered; " + foreground + ", or allow the call"
		var calls []string
		for _, p := range ire.PendingCalls() {
			if p.Name != "" {
				calls = append(calls, p.Name+" "+string(p.Args))
			}
		}
		payload = "[waiting on: " + strings.Join(calls, "; ") + "]"
	case err != nil:
		// The task's own cancel or the session's close: the task ends
		// cancelled, whatever this says.
		how, payload = "failed", err.Error()
	default:
		how, payload = "finished", res.Output.Text
	}
	header := fmt.Sprintf("[Background %s (call %s) %s after %s.]", what, callID, how, took)
	res.Output.Text = header + "\n" + clip(payload, answerBytes)
	return res
}

// dispatch is the tool the model is offered under a child tool's name:
// the child in the call, or as a task when the call says background.
type dispatch struct {
	fg agenttool.Tool
	b  *backgrounds
}

func (d *dispatch) Name() string        { return d.fg.Name() }
func (d *dispatch) Description() string { return d.fg.Description() }
func (d *dispatch) Strict() bool        { return agenttool.IsStrict(d.fg) }

// Parameters are the child tool's, and the background property.
func (d *dispatch) Parameters() json.RawMessage {
	var schema map[string]json.RawMessage
	if json.Unmarshal(d.fg.Parameters(), &schema) != nil {
		return d.fg.Parameters()
	}
	var props map[string]json.RawMessage
	if json.Unmarshal(schema["properties"], &props) != nil {
		return d.fg.Parameters()
	}
	prop, _ := json.Marshal(map[string]any{"type": "boolean", "description": backgroundDesc})
	props[backgroundArg] = prop
	// task's model argument lists the session's entries, which a struct
	// tag cannot.
	if raw, ok := props[modelField]; ok && d.b.modelDesc != "" && d.fg.Name() == "task" {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) == nil {
			m["description"], _ = json.Marshal(d.b.modelDesc)
			props[modelField], _ = json.Marshal(m)
		}
	}
	schema["properties"], _ = json.Marshal(props)
	out, err := json.Marshal(schema)
	if err != nil {
		return d.fg.Parameters()
	}
	return out
}

// Replay is the child tool's for a call that is not backgrounded; a
// backgrounded call's task is the harness's to find again, never run
// again (RFC 0002, Replay and resume).
func (d *dispatch) Replay(ctx context.Context, args json.RawMessage) agenttool.Replay {
	if bg, _ := splitBackground(args); bg {
		return agenttool.ReplayUnknown
	}
	return agenttool.ReplayOf(ctx, d.fg, args)
}

func (d *dispatch) Annotations() agenttool.Annotations { return agenttool.AnnotationsOf(d.fg) }

// Facts is the call's claim: the call itself and the model it names
// when that is not one of the session's two (model.go).
func (d *dispatch) Facts(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
	if d.b.facts == nil {
		return agenttool.Facts{}, nil
	}
	return d.b.facts(ctx, args)
}

// Execute runs the call's child in the call, or as a task.
func (d *dispatch) Execute(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	// The claim refused a model key in another case; so does the run,
	// whose decoder would take it for the model.
	if _, err := modelOf(call.Args); err != nil {
		return agenttool.Result{}, err
	}
	if d.Name() == "task" {
		if err := contextGone(call.Args); err != nil {
			return agenttool.Result{}, err
		}
	}
	if d.b.depth != nil {
		// The child's run, and every call inside it, is one level in.
		var err error
		if ctx, err = deeper(ctx, d.Name(), d.b.depth()); err != nil {
			return agenttool.Result{}, err
		}
	}
	bg, rest := splitBackground(call.Args)
	call.Args = rest
	if _, takes := agenttool.TasksFrom(ctx); !bg || !takes {
		return d.fg.Execute(ctx, call)
	}
	var in struct {
		Input string `json:"input"`
	}
	_ = json.Unmarshal(rest, &in)
	j, err := d.b.reserve(d.Name(), call.ID, in.Input)
	if err != nil {
		return agenttool.Result{}, err
	}
	// The harness rebases the work on its run's context; a fork reads
	// the parent's conversation from the call's, so it goes along.
	parent, _ := agentturn.TranscriptFromContext(ctx)
	level := ctx.Value(depthKey{})
	res, err := agenttool.RunAsTaskFunc(ctx, func(tctx context.Context) (agenttool.Result, error) {
		if parent != nil {
			tctx = agentturn.ContextWithTranscript(tctx, parent)
		}
		if level != nil {
			// The level counted above goes along too, so what a
			// background child starts is counted from it.
			tctx = context.WithValue(tctx, depthKey{}, level)
		}
		return j.result(d.fg.Execute(tctx, call))
	}, func(t agenttool.Task) agenttool.Result {
		d.b.mu.Lock()
		j.t = t
		d.b.mu.Unlock()
		what := "The " + d.Name() + " sub-agent"
		if d.Name() == ForkTool {
			what = "The fork"
		}
		return agenttool.Text(taskguide.Started(what, t.ID()))
	})
	if err != nil {
		d.b.release(j)
	}
	return res, err
}

// splitBackground reads the background argument and returns the
// arguments without it, which the child tools' decoders take.
func splitBackground(args json.RawMessage) (bool, json.RawMessage) {
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return false, args
	}
	raw, ok := m[backgroundArg]
	if !ok {
		return false, args
	}
	var bg bool
	_ = json.Unmarshal(raw, &bg)
	delete(m, backgroundArg)
	out, err := json.Marshal(m)
	if err != nil {
		return false, args
	}
	return bg, out
}

// wrap is the extension's WrapOwned function: the child tools become
// dispatchers.
func (b *backgrounds) wrap(t agenttool.Tool) agenttool.Tool {
	return &dispatch{fg: t, b: b}
}

// clip is s cut to at most n bytes at a character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}
