// Package tasks is dax-tasks, the extension that gives the model one set
// of tools for every task its calls start (agenttool RFC 0002, The
// harness's part): tasks lists them, task_output reads one's output
// early, and task_cancel stops one, whichever tool started it: a
// background process, a background sub-agent, an MCP server's tool.
// None waits for one: a model waits by ending its turn, which the
// task's end starts again (workspace-mcp's tools/taskguide).
//
// An agent's tools show the tasks its own calls handed back, and what runs in
// the workspace that another agent started with a tool
// this one holds, from the session's list (extension.Env.SharedTasks): a
// command a peer left running, say. Such a task says whose it is.
//
// A task's end reaches the model by itself, as the late result the
// session delivers; these tools never deliver it. The session, not this
// extension, owns each task: waiting on it, writing its records and
// delivering its end. The extension only learns each task a call hands
// back, from an after-tool hook that sees the call's result while it
// still holds the task, and keeps the handles of the running ones and of
// the last that ended.
//
// It is built only from what package extension offers any extension.
//
// Experimental: it follows agenttool RFC 0002 and changes with it.
package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/foreign"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-tasks.
const Name = "dax-tasks"

// CancelReason is the reason task_cancel cancels a task with
// (agenttool.ContextWithCancelReason). Only a task dax itself runs takes
// it, whose ended record then says "cancelled: by the model". A workspace
// tool's task is cancelled over MCP, and a message to a peer over A2A,
// neither of which carries a reason.
const CancelReason = "by the model"

const (
	// keepEnded is how many ended tasks the tools still answer for, of
	// each caller's and of the person's.
	keepEnded = 32
	// keepEndedAll is how many they answer for over all of those together,
	// so the callers of a long serve do not add up without end.
	keepEndedAll = 16 * keepEnded
	// show is the most of a task's output one call returns: its last
	// bytes.
	show = 16 << 10
	// cancelWait is how long task_cancel waits to see the task end.
	cancelWait = 5 * time.Second
	// endedShown is how many ended tasks a list shows of those whose result the
	// reader does not get, and how many tasks an id that fits several is said to
	// fit.
	endedShown = 5
	// lineMost is the most of a task's message its line shows.
	lineMost = 120
)

// endedNote is what task_output says of a task that has ended, in place of
// output: what a task prints is read while it runs and let go at its end,
// and its end, however it came, is the call's late result.
const endedNote = "[this task has ended; its output is no longer read here: its result is the call's late result, delivered once, by itself]"

// endedOtherNote is endedNote of a task of another agent, or of another
// conversation of the reader's, whose late result the reader does not get.
const endedOtherNote = "[this task has ended; its output is no longer read here]"

// detachedNote is what task_output says of a task whose handle stopped
// following it (agenttool.ErrTaskDetached): agentturn delivers no late
// result for it.
const detachedNote = "[the connection to this task was lost: it may still run there, but no result of it will come]"

// retiredWait is the tool that waited for a task to end, until
// v0.0.69. Waiting is ending the turn (workspace-mcp's tools/taskguide).
const retiredWait = "task_wait"

// names are the task tools, in the order they are offered.
var names = []string{taskguide.ListTool, taskguide.OutputTool, taskguide.CancelTool}

// New is dax-tasks. Its rules allow its tools, since they act only on
// tasks the session's own calls started, which the policy already
// decided on. Its tools are the kit's (control): an executor elsewhere
// would see none of the session's tasks.
func New() extension.Extension {
	return extension.Extension{
		Name:   Name,
		Owns:   names,
		Policy: policy.Rules{Allow: names},
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			// The session's agent, and an A2A caller's, hold every tool
			// the session has.
			r := &registry{env: env, holds: func(tool string) bool { _, ok := env.Tool(tool); return ok }}
			return []agentkit.Option{agentkit.WithTools(r.tools()...), agentkit.WithAfterToolCall(r.after)}, nil
		},
		// task_wait, which waited for a task until v0.0.69, is still
		// the harness's in the records that hold its calls.
		Origins:   extension.Harness(append(slices.Clone(names), retiredWait)...),
		Renderers: func(string) toolview.Renderers { return toolrender.Tasks() },
	}
}

// ForAgent is the task tools over a registry of their own, and the
// after-tool hook that feeds it, for one more agent of the session's
// that has tasks of its own and is not the session's main agent (a
// created peer of dax-a2a). holds are the names of the tools that agent
// holds. The tools list, read and cancel the tasks that agent's calls
// handed back, which the hook must see: put the tools in the agent's
// configuration and chain the hook into its AfterToolCall. With them are
// the tasks on env's list (extension.Env.SharedTasks) of the tools
// it holds, which other agents started; env reads who the agent is from
// the context of each call of these tools (extension.WithAgentName).
// The shipped rule that allows the three names (New) decides them for
// that agent as for the main one.
func ForAgent(env extension.Env, holds []string) (tools []agenttool.Tool, after func(context.Context, agentturn.ToolResultInfo) (*agentturn.ToolOverride, error)) {
	holds = slices.Clone(holds)
	r := &registry{env: env, holds: func(tool string) bool { return slices.Contains(holds, tool) }}
	return r.tools(), r.after
}

// registry is the tasks one agent's calls handed back, and what it has
// read of others'.
type registry struct {
	// env is the session, nil for a registry that shows its own tasks
	// alone; holds says which tools the reading agent holds.
	env   extension.Env
	holds func(tool string) bool

	mu   sync.Mutex
	all  []*entry
	byID map[string]*entry
	// gone counts, by caller, the ended tasks dropped from all (trim).
	gone map[string]int
	// others are the tasks of the session's list that are not in all, as
	// the reading agent knows them.
	others map[otherKey]*entry
}

// otherKey names a task of the session's list to one reader: the caller's
// conversation (entry.caller) and the task's ID.
type otherKey struct{ caller, id string }

// entry is one task, as the tools know it.
type entry struct {
	id, call, tool string
	// args are the call's, for a task that does not say what it is about.
	args    json.RawMessage
	started time.Time
	task    agenttool.Task
	// read is the output offset the reading agent has read to, under the
	// registry's mu.
	read int64
	// caller is the A2A caller's conversation whose call handed the task
	// back (extension.Env.Caller), "" the person's: the agents of each see
	// their own alone.
	caller string
	// session is the session of the run whose call handed the task back, which
	// its end is told to: a made agent's conversations share one registry.
	session string
	// other is set for another agent's task, whose end the reader is not
	// told, and by says in its line whose it is.
	other bool
	by    string
}

// caller is the A2A caller's conversation ctx is, "" for the person's.
func (r *registry) caller(ctx context.Context) string {
	if r.env == nil {
		return ""
	}
	who, ok := r.env.Caller(ctx)
	if !ok {
		return ""
	}
	return who
}

// after is the after-tool hook: it keeps each task a call hands back,
// and never changes the result.
func (r *registry) after(ctx context.Context, info agentturn.ToolResultInfo) (*agentturn.ToolOverride, error) {
	if info.Err != nil || info.Result.Task == nil {
		return nil, nil
	}
	call, tool, args := "", "?", json.RawMessage(nil)
	if info.Call != nil {
		call, tool, args = info.Call.CallID, info.Call.Name, json.RawMessage(info.Call.Arguments)
	}
	if info.Tool != nil {
		tool = info.Tool.Name()
	}
	r.add(ctx, call, tool, args, info.Result.Task)
	return nil, nil
}

// add keeps t, handed back by the call call of tool with args, on ctx.
func (r *registry) add(ctx context.Context, call, tool string, args json.RawMessage, t agenttool.Task) {
	caller := r.caller(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = map[string]*entry{}
	}
	if had, ok := r.byID[t.ID()]; ok {
		if sameTask(had.task, t) || !had.ended() {
			return
		}
		// The ID is another task's now, whose owner uses it again.
		r.all = slices.DeleteFunc(r.all, func(e *entry) bool { return e == had })
	}
	e := &entry{id: t.ID(), call: call, tool: tool, args: args, started: time.Now(), task: t, caller: caller, session: session.SessionIDFromContext(ctx)}
	r.all = append(r.all, e)
	r.byID[e.id] = e
	r.trim(caller)
}

// trim drops caller's oldest ended tasks past keepEnded, and then anyone's
// past keepEndedAll. The caller holds mu.
func (r *registry) trim(caller string) {
	r.drop(keepEnded, func(e *entry) bool { return e.caller == caller && e.ended() })
	r.drop(keepEndedAll, (*entry).ended)
}

// drop drops the oldest of the entries of admits past most. The caller
// holds mu.
func (r *registry) drop(most int, of func(*entry) bool) {
	ended := 0
	for _, e := range r.all {
		if of(e) {
			ended++
		}
	}
	for ; ended > most; ended-- {
		i := slices.IndexFunc(r.all, of)
		delete(r.byID, r.all[i].id)
		if r.gone == nil {
			r.gone = map[string]int{}
		}
		r.gone[r.all[i].caller]++
		r.all = slices.Delete(r.all, i, i+1)
	}
}

func (e *entry) ended() bool {
	select {
	case <-e.task.Done():
		return true
	default:
		return false
	}
}

// elsewhere says that e's end is told to another conversation of the agent's
// than the one ctx is. A reader whose session is not known is no other one.
func (e *entry) elsewhere(ctx context.Context) bool {
	here := session.SessionIDFromContext(ctx)
	return !e.other && e.session != "" && here != "" && e.session != here
}

// view is the tasks the agent on ctx sees: its own, oldest first, then
// those of the session's list that are not among them, each once.
func (r *registry) view(ctx context.Context) []*entry {
	caller := r.caller(ctx)
	var shared []extension.SharedTask
	if r.env != nil {
		// With no lock held: the session asks holds, which asks the kit.
		shared = r.env.SharedTasks(ctx, r.holds)
	}
	// Only the conversation's own agent has no name.
	unnamed := extension.AgentNameFrom(ctx) == ""
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*entry
	seen := map[string]bool{}
	for _, e := range r.all {
		if e.caller == caller {
			out = append(out, e)
			seen[e.id] = true
		}
	}
	used := map[otherKey]bool{}
	for _, s := range shared {
		id := s.Task.ID()
		if seen[id] {
			continue
		}
		seen[id] = true
		k := otherKey{caller, id}
		used[k] = true
		e := r.others[k]
		// Another handle of the task, one taken up again say, is the one
		// read from now on, from where the reader had got to.
		if e == nil || !sameTask(e.task, s.Task) {
			n := &entry{id: id, call: s.Call, tool: s.Tool, args: s.Args, started: s.Started, task: s.Task, caller: caller}
			if e != nil {
				n.read = e.read
			}
			e = n
			// A task with no agent's name is the conversation's own
			// agent's, one taken up again after a resume say: to that
			// agent it is not another's.
			switch {
			case s.Agent != "":
				e.other, e.by = true, "(started by the agent "+foreign.ID(s.Agent)+")"
			case unnamed:
			case caller == "":
				e.other, e.by = true, "(started by the main agent)"
			default:
				e.other, e.by = true, "(started by another agent)"
			}
			if r.others == nil {
				r.others = map[otherKey]*entry{}
			}
			r.others[k] = e
		}
		out = append(out, e)
	}
	for k, e := range r.others {
		if !used[k] && e.ended() {
			delete(r.others, k)
		}
	}
	return out
}

// sameTask says a and b are one handle. One of a type that cannot be
// compared is never told to be.
func sameTask(a, b agenttool.Task) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	return va.Comparable() && vb.Comparable() && a == b
}

// find is the task id names, of those the agent on ctx sees: by its whole
// id, by the end of it a list shows (foreign.Short), by a unique beginning or
// end of at least 6 characters, or by the ID of the call that started it; as it
// is or quoted, as foreign.ID writes one. A part of an id that fits two tasks
// names neither, whosever they are; of two agents' calls of one ID, the reader's
// own is taken.
func (r *registry) find(ctx context.Context, id string) (*entry, error) {
	id = strings.TrimSpace(id)
	if u, err := strconv.Unquote(id); err == nil && strings.HasPrefix(id, `"`) {
		id = u
	}
	var own, calls, hits []*entry
	for _, e := range r.view(ctx) {
		switch {
		case e.id == id:
			return e, nil
		case e.call == id && !e.other:
			own = append(own, e)
		case e.call == id:
			calls = append(calls, e)
		case len(id) >= 6 && (strings.HasPrefix(e.id, id) || strings.HasSuffix(e.id, id)):
			hits = append(hits, e)
		}
	}
	for _, by := range [][]*entry{own, calls} {
		if len(by) > 0 {
			hits = by
			break
		}
	}
	switch len(hits) {
	case 0:
		return nil, fmt.Errorf("no task %q; %s lists them", id, taskguide.ListTool)
	case 1:
		return hits[0], nil
	}
	var fit []string
	for _, e := range hits[:min(len(hits), endedShown)] {
		fit = append(fit, strings.TrimSpace(foreign.ID(e.id)+" "+foreign.Work(e.task, e.tool, e.args)+" "+e.by))
	}
	return nil, fmt.Errorf("%q fits %d tasks: %s; give the whole id", id, len(hits), strings.Join(fit, "; "))
}

// line is e in one line: the short id, how long it runs, what it is about, and
// where it is. All that is another's text, the task's ID, what it is about, its
// status and message, an agent's name and an error reading it, is quoted where
// not plain (package foreign).
func (r *registry) line(ctx context.Context, e *entry) string {
	st, err := e.task.State(ctx)
	return e.line(r.ids(ctx), st, err)
}

// ids are the IDs of the tasks the agent on ctx sees, among which each has its
// short one.
func (r *registry) ids(ctx context.Context) []string {
	return idsOf(r.view(ctx))
}

func idsOf(tasks []*entry) []string {
	ids := make([]string, len(tasks))
	for i, e := range tasks {
		ids[i] = e.id
	}
	return ids
}

// line is registry.line for a state already read, or the error reading it.
func (e *entry) line(ids []string, st agenttool.TaskState, err error) string {
	parts := []string{foreign.ID(foreign.Short(e.id, ids))}
	if err == nil && !st.Status.Terminal() && !e.started.IsZero() {
		parts = append(parts, fmt.Sprintf("%4s", since(e.started)))
	}
	parts = append(parts, foreign.Work(e.task, e.tool, e.args))
	switch msg := oneLine(st.Message); {
	case err != nil:
		parts = append(parts, "state unreadable: "+strconv.Quote(oneLine(err.Error())))
	default:
		if st.Status != agenttool.TaskWorking {
			parts = append(parts, foreign.Status(st.Status))
		}
		if msg != "" && msg != string(st.Status) {
			parts = append(parts, strconv.Quote(msg))
		}
	}
	if e.by != "" {
		parts = append(parts, e.by)
	}
	return strings.Join(parts, "  ")
}

// since is how long ago t was, to the minute after the first.
func since(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// listArgs are the tasks tool's arguments: none.
type listArgs struct{}

// outputArgs are task_output's arguments.
type outputArgs struct {
	ID string `json:"id" desc:"the task's id, as the call that started it and tasks give it"`
}

// cancelArgs are task_cancel's arguments.
type cancelArgs struct {
	ID string `json:"id" desc:"the task's id"`
}

// tools are the three task tools over r.
func (r *registry) tools() []agenttool.Tool {
	return []agenttool.Tool{
		agenttool.New(taskguide.ListTool, taskguide.ListDesc, func(ctx context.Context, _ listArgs) (string, error) {
			return r.list(ctx), nil
		}),
		agenttool.New(taskguide.OutputTool, taskguide.OutputDesc, r.outputTool),
		agenttool.New(taskguide.CancelTool, taskguide.CancelDesc, r.cancelTool),
	}
}

func (r *registry) outputTool(ctx context.Context, in outputArgs) (string, error) {
	e, err := r.find(ctx, in.ID)
	if err != nil {
		return "", err
	}
	return r.output(ctx, e), nil
}

func (r *registry) cancelTool(ctx context.Context, in cancelArgs) (string, error) {
	e, err := r.find(ctx, in.ID)
	if err != nil {
		return "", err
	}
	if e.ended() {
		return r.line(ctx, e) + "\n[already ended; nothing to cancel]", nil
	}
	// The cancel outlives the call, which an abort may end.
	if err := e.task.Cancel(agenttool.ContextWithCancelReason(context.WithoutCancel(ctx), CancelReason)); err != nil {
		return "", err
	}
	// Its end is told to the conversation whose call started it, and no other.
	done, asked := "[cancelled; its end comes to you as the call's late result]", "[cancel asked; it has not ended yet, and its end comes to you as the call's late result]"
	switch {
	case e.other:
		done, asked = "[cancelled]", "[cancel asked; it has not ended yet]"
	case e.elsewhere(ctx):
		done, asked = "[cancelled; its end goes to your other conversation, which started it]", "[cancel asked; it has not ended yet, and its end goes to your other conversation, which started it]"
	}
	t := time.NewTimer(cancelWait)
	defer t.Stop()
	select {
	case <-e.task.Done():
		return r.line(ctx, e) + "\n" + done, nil
	case <-t.C:
		return r.line(ctx, e) + "\n" + asked, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// list is what runs, the longest waited for first; the latest of those that ended
// with nobody to tell the reader, other agents' and its own that the session no
// longer follows (detachedNote); and how many more of its own ended, whose results
// come by themselves, once each: to the conversation as it is then, which the person
// may since have continued from an earlier entry, or to another of a made agent's.
func (r *registry) list(ctx context.Context) string {
	all := r.view(ctx)
	if len(all) == 0 {
		return "no tasks"
	}
	slices.SortStableFunc(all, func(a, b *entry) int {
		if a.started.IsZero() != b.started.IsZero() {
			if a.started.IsZero() {
				return 1
			}
			return -1
		}
		return a.started.Compare(b.started)
	})
	type end struct {
		line string
		at   time.Time
	}
	ids := idsOf(all)
	var running []string
	var untold []end
	r.mu.Lock()
	mine := r.gone[r.caller(ctx)]
	r.mu.Unlock()
	for _, e := range all {
		over := e.ended()
		st, err := e.task.State(ctx)
		if over && !e.other && !errors.Is(st.Err, agenttool.ErrTaskDetached) {
			mine++
			continue
		}
		line := "  " + e.line(ids, st, err)
		if over {
			untold = append(untold, end{line, st.Updated})
			continue
		}
		running = append(running, line)
	}
	lines := []string{"nothing is running"}
	if len(running) > 0 {
		lines = append([]string{fmt.Sprintf("%d running", len(running))}, running...)
	}
	if len(untold) > 0 {
		slices.SortStableFunc(untold, func(a, b end) int { return b.at.Compare(a.at) })
		lines = append(lines, "ended or out of reach, with no result coming to you, the latest first")
		for _, t := range untold[:min(len(untold), endedShown)] {
			lines = append(lines, t.line)
		}
		if older := len(untold) - endedShown; older > 0 {
			lines = append(lines, fmt.Sprintf("  and %d older", older))
		}
	}
	if mine > 0 {
		lines = append(lines, fmt.Sprintf("%d of yours ended. The result of each is delivered once, by itself; one you lack may have gone to another branch or conversation of yours. %s says how one of the latest ended, given the id of the call that started it, if you still have it.", mine, taskguide.OutputTool))
	}
	return strings.Join(lines, "\n")
}

// output is e's line and its output since the reader's last read of it,
// the last show bytes of that; or, for a task whose owner keeps no
// output (agenttool.TaskOutput), its line alone, which holds its message.
// An ended task's output is not read (endedNote), nor that of one the
// session no longer follows (detachedNote).
func (r *registry) output(ctx context.Context, e *entry) string {
	ended := endedNote
	if e.other || e.elsewhere(ctx) {
		ended = endedOtherNote
	}
	st, err := e.task.State(ctx)
	head := e.line(r.ids(ctx), st, err)
	if n, ok := e.task.(extension.NamedTask); ok {
		if names := n.Names(); names != "" {
			head += "  (" + names + ")"
		}
	}
	switch {
	case err != nil:
		return head
	case errors.Is(st.Err, agenttool.ErrTaskDetached):
		return head + "\n" + detachedNote
	case st.Status.Terminal():
		return head + "\n" + ended
	}
	to, ok := e.task.(agenttool.TaskOutput)
	if !ok {
		return head + "\n[this task keeps no output; its message is in the line above]"
	}
	r.mu.Lock()
	since := e.read
	r.mu.Unlock()
	text, next, err := to.Output(ctx, since)
	if err != nil {
		return head + "\n[output unreadable: " + strconv.Quote(oneLine(err.Error())) + "]"
	}
	if len(text) == 0 && next > since {
		// No bytes of what was written since: the task ended as it was
		// read, and its output was let go. Its line says so by now.
		return r.line(ctx, e) + "\n" + ended
	}
	dropped := next - int64(len(text)) - since
	if len(text) > show {
		dropped += int64(len(text) - show)
		text = text[len(text)-show:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
			dropped++
		}
	}
	r.mu.Lock()
	e.read = max(e.read, next)
	r.mu.Unlock()
	var b strings.Builder
	b.WriteString(head)
	switch {
	case dropped > 0:
		fmt.Fprintf(&b, "\n[%d bytes of new output left out; the last %d follow]\n", dropped, len(text))
	case len(text) > 0:
		b.WriteByte('\n')
	default:
		b.WriteString("\n[no new output]")
	}
	b.Write(text)
	return strings.TrimRight(b.String(), "\n")
}

// oneLine is s on one line, cut to lineMost bytes.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > lineMost {
		n := lineMost
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "…"
	}
	return s
}
