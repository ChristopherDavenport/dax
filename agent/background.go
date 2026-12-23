package agent

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/foreign"
)

// The model is told what it has in motion in a background note: one
// hidden input item (agentturn.Hidden: in the model's context and the
// record, not shown) appended to the input that starts a run, the
// person's prompt or a delivery with no run going. It sits at the end of
// the input, so it costs only its own tokens and keeps the provider's
// cached prefix, and it is on the record, so the request hash holds.
// It is sent only when the set in motion (each item's kind, id and
// state) differs from what the last note told, never mid-run, and not
// when nothing is in motion: each end is delivered as a message anyway.

// noteHead is the background note's first line.
const noteHead = "[Background, still running]"

// movingWhat is the most runes of an item's What the note shows.
const movingWhat = 80

// track is extension.Env.InMotion and extension.ToolEnv.InMotion.
func (s *Session) track(list func() []extension.Moving) {
	if list == nil {
		return
	}
	s.inMotionMu.Lock()
	defer s.inMotionMu.Unlock()
	s.inMotion = append(s.inMotion, list)
}

// InMotion is the background work still in motion that the extensions
// registered (extension.Env.InMotion), in the order they registered:
// what the background note tells and the status line counts.
func (s *Session) InMotion() []extension.Moving {
	s.inMotionMu.Lock()
	lists := slices.Clone(s.inMotion)
	s.inMotionMu.Unlock()
	var out []extension.Moving
	for _, fn := range lists {
		out = append(out, fn()...)
	}
	return out
}

// Listening counts what may start a run of the session's on its own,
// as agenttool RFC 0002 has a host count it: from what the record
// declares, an open task or a watched source with consent, and the
// background work that runs outside tasks.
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
	// Background work that runs as no task (extension.Moving.Task
	// false) is not counted: its end is delivered for the next run and
	// starts none (deliver), so it cannot make the session listen.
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
	// The main agent is told the main conversation's work: what an
	// agent with work of its own started (extension.Moving.Owner, a
	// created peer's process) is that agent's, and the main agent has
	// the peer's task in the list instead.
	items := slices.DeleteFunc(s.InMotion(), func(m extension.Moving) bool { return m.Owner != "" })
	key := movingKey(items)
	s.inMotionMu.Lock()
	same := key == s.told
	if len(items) == 0 {
		// Nothing in motion: no note, and the next set is told afresh.
		s.told = ""
	}
	s.inMotionMu.Unlock()
	if same || len(items) == 0 {
		return nil, func() {}
	}
	return agentturn.Hidden(openresponses.UserText(backgroundText(items))), func() {
		s.inMotionMu.Lock()
		s.told = key
		s.inMotionMu.Unlock()
	}
}

// idle says no run is going and none waits on a person, so the input a
// delivery takes starts a run of its own.
func (s *Session) idle() bool {
	st := s.ag.State()
	return !st.Running && !st.Held && len(st.Pending) == 0
}

// movingKey is what a note tells of items: each one's kind, id and
// state, so a change of any is told again.
func movingKey(items []extension.Moving) string {
	var b strings.Builder
	for _, m := range items {
		fmt.Fprintf(&b, "%s\x00%s\x00%s\n", m.Kind, m.ID, movingState(m))
	}
	return b.String()
}

// movingState is m's state, running when the extension gave none.
func movingState(m extension.Moving) string {
	if m.State == "" {
		return "running"
	}
	return m.State
}

// backgroundText is the note for items: the head line, then one line
// each, kind, id (foreign.ID: a peer's task ID is a remote's), what
// (quoted, one line, cut) and start clock time, and the state when it is
// not running. What is the model's own words (a command, a task).
func backgroundText(items []extension.Moving) string {
	var b strings.Builder
	b.WriteString(noteHead)
	for _, m := range items {
		fmt.Fprintf(&b, "\n- %s %s %s since %s", oneWord(m.Kind), foreign.ID(m.ID),
			strconv.Quote(cutRunes(strings.Join(strings.Fields(m.What), " "), movingWhat)), m.Started.Format("15:04:05"))
		if st := movingState(m); st != "running" {
			fmt.Fprintf(&b, " (%s)", oneWord(st))
		}
	}
	return b.String()
}

// oneWord is s with its white space closed up, so a kind or a state the
// extension gives cannot start a line of its own.
func oneWord(s string) string { return strings.Join(strings.Fields(s), "_") }

// cutRunes is s cut to n runes, with … for what was cut.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
