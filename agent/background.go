package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/foreign"
)

// The model is told what it has in motion in a background note: one
// hidden input item (agentturn.Hidden: in the model's context and the
// record, not shown) appended to the input that starts a run, the
// person's prompt or a delivery with no run going. It sits at the end of
// the input, so it costs only its own tokens and keeps the provider's
// cached prefix, and it is on the record, so the request hash holds.
//
// The set in motion is the main agent's open tasks (agentturn's
// Agent.Tasks) and nothing else: whatever runs on after its call is a
// task the agent holds, wherever the tool ran and whoever offers it. A
// created peer's own tasks are the peer's agent's, and a fork takes none.
// What the note says of a task is what the session saw of the call that
// handed it back (taskCall).
//
// It is sent only when the set (each task's tool and id, in whatever
// order) differs from what the last note told, never mid-run, and not
// when no task is open: each end is delivered as a message anyway.

// noteHead is the background note's first line.
const noteHead = "[Background, still running]"

// movingWhat is the most runes of a task's words the note shows.
const movingWhat = 80

// taskCall is what the session keeps of the call that handed back a
// task, by call ID, until the task ends.
type taskCall struct {
	id, tool string
	args     json.RawMessage
	// started is when the call handed the task back, zero when not known.
	started time.Time
	// task is the task's handle, by which the entry is dropped once it
	// has ended.
	task agenttool.Task
}

// keepTaskCall is the after-tool hook that keeps what the background note
// says of each task a call of the main agent's hands back. It never
// changes the result. The main agent's configuration is copied whole for
// the agents of A2A callers (PeerConfig) and of an eval (eval.go), so it
// runs for their calls too: a caller's is left out, since a caller is told
// nothing and its tasks are not the main agent's, and what an eval's agent
// keeps is never read, no note being built for it.
func (s *Session) keepTaskCall(ctx context.Context, info agentturn.ToolResultInfo) (*agentturn.ToolOverride, error) {
	if info.Err != nil || info.Result.Task == nil || info.Call == nil {
		return nil, nil
	}
	if _, ok := callerOf(ctx); ok {
		return nil, nil
	}
	s.noteMu.Lock()
	defer s.noteMu.Unlock()
	s.keepTask(info.Call.CallID, taskCall{
		id: info.Result.Task.ID(), tool: info.Call.Name, args: json.RawMessage(info.Call.Arguments),
		started: time.Now(), task: info.Result.Task,
	})
	return nil, nil
}

// keepTask keeps c for the call callID, under noteMu.
func (s *Session) keepTask(callID string, c taskCall) {
	if s.taskCalls == nil {
		s.taskCalls = map[string]taskCall{}
	}
	s.taskCalls[callID] = c
}

// keepResumed keeps c for the call callID, whose task the agent was just
// told to take up again, when the agent holds the task: a lost one leaves
// nothing. Until it is kept a note tells the task from the conversation,
// with no time (openTasks); no lock is held over the resume, which runs a
// tool and may ask a server.
func (s *Session) keepResumed(callID string, c taskCall) {
	t, ok := s.ag.Tasks()[callID]
	// A lost task may still be among the agent's for a moment, ended.
	if !ok || t.ID() != c.id || taskEnded(t) {
		return
	}
	c.task = t
	s.noteMu.Lock()
	defer s.noteMu.Unlock()
	s.keepTask(callID, c)
}

// recordedTaskCall is what the entries of a resumed session's path say of
// the task taskID of the call callID, of the tool tool: the call's
// arguments, from its function_call item, and when the task started, from
// the call's first started agenttool.Background record of it (a resumed
// task writes another).
func recordedTaskCall(path []agentsession.Entry, callID, tool, taskID string) taskCall {
	c := taskCall{id: taskID, tool: tool}
	for _, e := range path {
		switch e := e.(type) {
		case *agentsession.ItemEntry:
			if call, ok := e.Item.(*openresponses.FunctionCall); ok && call.CallID == callID {
				c.args = json.RawMessage(call.Arguments)
			}
		case *agentsession.CustomEntry:
			var bg agenttool.Background
			if e.NS != agenttool.BackgroundNS || e.CallID != callID || !c.started.IsZero() || json.Unmarshal(e.Data, &bg) != nil {
				continue
			}
			if bg.Phase == agenttool.BackgroundStarted && bg.Kind == agenttool.BackgroundKindTask && bg.ID == taskID {
				c.started = bg.At
			}
		}
	}
	return c
}

// openTask is one open task as the note tells it.
type openTask struct {
	callID, id, tool, words string
	started                 time.Time
}

// openTasks is the main agent's open tasks, oldest first, those whose
// start is not known last. It asks no task its state, which for a remote
// one can be a call over the network: a run's start does not wait on one.
func (s *Session) openTasks() []openTask {
	if s.ag == nil {
		return nil
	}
	tasks := s.ag.Tasks()
	for callID, t := range tasks {
		// Ended, and its late result on its way.
		if taskEnded(t) {
			delete(tasks, callID)
		}
	}
	kept := make(map[string]taskCall, len(tasks))
	var unseen []string
	s.noteMu.Lock()
	for callID, c := range s.taskCalls {
		if taskEnded(c.task) {
			delete(s.taskCalls, callID)
		}
	}
	for callID, t := range tasks {
		if c, ok := s.taskCalls[callID]; ok && c.id == t.ID() {
			kept[callID] = c
		} else {
			unseen = append(unseen, callID)
		}
	}
	s.noteMu.Unlock()
	// An extension's TaskWords is called with no lock held.
	out := make([]openTask, 0, len(tasks))
	for callID, c := range kept {
		out = append(out, openTask{callID: callID, id: c.id, tool: c.tool, words: s.taskWords(c.tool, c.args), started: c.started})
	}
	// A task whose hand-back no hook saw, a call cut as it returned: the
	// conversation holds its call, and nothing says when it started.
	if len(unseen) > 0 {
		calls := map[string]*openresponses.FunctionCall{}
		for _, it := range s.ag.State().Transcript {
			if call, ok := it.(*openresponses.FunctionCall); ok {
				calls[call.CallID] = call
			}
		}
		for _, callID := range unseen {
			o := openTask{callID: callID, id: tasks[callID].ID(), tool: "?"}
			if call := calls[callID]; call != nil {
				o.tool, o.words = call.Name, s.taskWords(call.Name, json.RawMessage(call.Arguments))
			}
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b openTask) int {
		if a.started.IsZero() != b.started.IsZero() {
			if a.started.IsZero() {
				return 1
			}
			return -1
		}
		return cmp.Or(a.started.Compare(b.started), cmp.Compare(a.callID, b.callID))
	})
	return out
}

// taskEnded says t has ended.
func taskEnded(t agenttool.Task) bool {
	select {
	case <-t.Done():
		return true
	default:
		return false
	}
}

// taskWords is what a task's line says of its call: the words the tool's
// extension picks from the arguments (extension.Extension.TaskWords), and
// else the arguments as compact JSON.
func (s *Session) taskWords(tool string, args json.RawMessage) string {
	if fn := s.words[tool]; fn != nil {
		if w := fn(tool, args); strings.TrimSpace(w) != "" {
			return w
		}
	}
	var b bytes.Buffer
	if json.Compact(&b, args) == nil {
		return b.String()
	}
	return string(args)
}

// Listening counts what may start a run of the session's on its own,
// as agenttool RFC 0002 has a host count it: from what the record
// declares, an open task or a watched source with consent.
type Listening struct {
	// Tasks is the agent's tasks still running: background processes
	// and sub-agents run as tasks among them.
	Tasks int
	// Sources is the watched sources whose started record carries a
	// consent, whose events may start a run.
	Sources int
}

// Total is all that l counts.
func (l Listening) Total() int { return l.Tasks + l.Sources }

// Listening is what may start a run of the session's now (Listening):
// what herdr's idle report and the status line's bg segment count.
func (s *Session) Listening() Listening {
	var l Listening
	if s.ag != nil {
		l.Tasks = len(s.ag.Tasks())
		for _, w := range s.ag.Watched() {
			if w.Consent != "" {
				l.Sources++
			}
		}
	}
	// Background work that runs as no task is not counted: its end is
	// delivered for the next run and starts none (deliver), so it cannot
	// make the session listen.
	return l
}

// backgroundNote is the note to append to the input of a run about to
// start, or nil when there is none to send, with told, to call once
// the input is taken, so the same set is not told again. An A2A
// caller's conversation is not told the person's work.
func (s *Session) backgroundNote(ctx context.Context) (note openresponses.Item, told func()) {
	if _, ok := callerOf(ctx); ok {
		return nil, func() {}
	}
	tasks := s.openTasks()
	key := taskKey(tasks)
	s.noteMu.Lock()
	same := key == s.told
	if len(tasks) == 0 {
		// Nothing in motion: no note, and the next set is told afresh.
		s.told = ""
	}
	s.noteMu.Unlock()
	if same || len(tasks) == 0 {
		return nil, func() {}
	}
	return agentturn.Hidden(openresponses.UserText(backgroundText(tasks))), func() {
		s.noteMu.Lock()
		s.told = key
		s.noteMu.Unlock()
	}
}

// idle says no run is going and none waits on a person, so the input a
// delivery takes starts a run of its own.
func (s *Session) idle() bool {
	st := s.ag.State()
	return !st.Running && !st.Held && len(st.Pending) == 0
}

// taskKey is what a note tells of tasks: each one's tool and id, so a
// change of the set is told again, and a change of its order, as when a
// task's start stops being known, is not.
func taskKey(tasks []openTask) string {
	lines := make([]string, len(tasks))
	for i, t := range tasks {
		lines[i] = fmt.Sprintf("%q %q", t.tool, t.id)
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// backgroundText is the note for tasks: the head line, then one line
// each, tool, task id (what task_cancel takes), the words of its call
// (quoted, one line, cut) and the clock time it started, left out when
// not known. The words are the model's own (a command, a task). A tool's
// name and a task's ID may be a remote's, so each is written by
// foreign.ID: quoted unless plain, and cut when very long.
func backgroundText(tasks []openTask) string {
	var b strings.Builder
	b.WriteString(noteHead)
	for _, t := range tasks {
		fmt.Fprintf(&b, "\n- %s %s %s", foreign.ID(t.tool), foreign.ID(t.id),
			strconv.Quote(cutRunes(strings.Join(strings.Fields(t.words), " "), movingWhat)))
		if !t.started.IsZero() {
			fmt.Fprintf(&b, " since %s", t.started.Local().Format("15:04:05"))
		}
	}
	return b.String()
}

// cutRunes is s cut to n runes, with … for what was cut.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
