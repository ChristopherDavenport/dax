package agent

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentkit"

	"github.com/ChristopherDavenport/dax/extension"
)

// PartBackground is the id of the instructions part that lists the
// background work still in motion (extension.Env.InMotion): the
// processes and sub-agents the model started and went on without.
//
// It is a part, rendered for every request, and not a message, so it
// survives scroll-back and compaction, and the record writes each new
// text as a config delta with its source. It is the last part, so a
// change re-sends the least of the system prompt; but instructions head
// the request, so each change still costs the provider's cached prefix
// of the transcript once. Its text holds no elapsed time, only what
// changes when work starts, ends or changes state, and it is left out
// when nothing is in motion.
const PartBackground = "background"

// movingWhat is the most runes of an item's What the block shows.
const movingWhat = 120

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
// what the background part lists and the status line counts.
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

// backgroundPart renders PartBackground. An A2A caller's conversation is
// not shown the person's work.
func (s *Session) backgroundPart(ctx context.Context) (agentkit.PartRender, error) {
	if _, ok := callerOf(ctx); ok {
		return agentkit.PartRender{}, nil
	}
	return agentkit.PartRender{Text: backgroundBlock(s.InMotion())}, nil
}

// backgroundBlock is the part's text for items, empty for none. What is
// the model's own words (a command, a task), quoted and cut to a line.
func backgroundBlock(items []extension.Moving) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Background work in motion\n\n")
	b.WriteString("What you started in the background and is still in motion, listed again with each request so it is known after the call that started it has scrolled back. " +
		"Each one's end is delivered to you as a message; do not poll for it.\n\n")
	for _, m := range items {
		state := m.State
		if state == "" {
			state = "running"
		}
		fmt.Fprintf(&b, "- %s %s, %s, started %s: %s\n", oneWord(m.Kind), oneWord(m.ID), oneWord(state),
			m.Started.Format("15:04:05"), strconv.Quote(cutRunes(strings.Join(strings.Fields(m.What), " "), movingWhat)))
	}
	return strings.TrimRight(b.String(), "\n")
}

// oneWord is s with its white space closed up, so an id or a state the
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
