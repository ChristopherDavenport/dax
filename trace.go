package dax

// This file is dax sessions trace: agentsession's Trace over the store, printed
// for a person. The walk is the library's; here are the words of dax's record it
// is given, and how a step reads.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// traceWords are the words of dax's record that say another agent's part in it:
// where an agent says it wrote its words, when that could not be checked, and the
// trigger of a message over A2A (agentturn's front/a2a).
var traceWords = agentsession.TraceWords{Claims: []string{a2amcp.ReachedNS}, Callers: []string{"a2a"}}

// traceEdges are the words for a step's edge, between what came in and where
// from. An edge not here is said as it is.
var traceEdges = map[string]string{
	agentsession.TraceParents:       "written in",
	agentsession.TraceCopiedFrom:    "copied from",
	agentsession.TraceCallee:        "from other work",
	agentsession.TraceMessage:       "sent from",
	agentsession.TraceBranchSummary: "made from",
	agentsession.TraceCompaction:    "sums up what came before it in",
	agentsession.TraceBase:          "forked from",
	agentsession.TraceParentSession: "started by",
	agentsession.TraceClaim:         "said by the agent to be written in",
	agentsession.RelSubsession:      "from",
	agentsession.RelPeer:            "from",
	agentsession.RelJudgedBy:        "judged in",
}

// runTrace prints what fed an entry of a session, its last answer for "": each
// step back into another session, and why the trail stops where it does.
func runTrace(ctx context.Context, w io.Writer, root, id, entry string) error {
	store, err := cas.Open(root, cas.WithReadOnly())
	if err != nil {
		return err
	}
	defer store.Close()
	s, err := store.Open(ctx, id)
	if err != nil {
		return err
	}
	if entry, err = tracedEntry(s, entry); err != nil {
		return err
	}
	held := map[string]*agentsession.Session{id: s}
	steps, err := agentsession.Trace(s, entry, func(id string) (*agentsession.Session, error) {
		s, err := store.Open(ctx, id)
		if errors.Is(err, agentsession.ErrNoSession) {
			return nil, nil
		}
		held[id] = s
		return s, err
	}, traceWords)
	if err != nil {
		return err
	}
	stops := 0
	for _, st := range steps {
		if st.Err != nil {
			stops++
		}
		fmt.Fprintln(w, traceLine(st, held))
	}
	switch {
	case len(steps) == 1:
		fmt.Fprintln(w, "Nothing came in from another agent or session.")
	case stops == 0:
		fmt.Fprintln(w, "The trail is whole.")
	default:
		fmt.Fprintf(w, "The trail stops at %d of %d steps.\n", stops, len(steps)-1)
	}
	return nil
}

// tracedEntry is the entry of s that arg names, by its id or the beginning of
// its hash, and the last answer for "".
func tracedEntry(s *agentsession.Session, arg string) (string, error) {
	if arg == "" {
		for _, e := range slices.Backward(s.Path(s.Leaf())) {
			if it, ok := e.(*agentsession.ItemEntry); ok && it.ResponseID != "" {
				if _, ok := it.Item.(*openresponses.Message); ok {
					return it.ID, nil
				}
			}
		}
		return "", errors.New("the session holds no answer yet; give an entry of it")
	}
	if id, ok := s.Resolve(arg); ok {
		return id, nil
	}
	var found []string
	for _, e := range s.Entries() {
		if id := e.Base().ID; strings.HasPrefix(shortEntry(id, len(id)), strings.TrimPrefix(arg, agentsession.HashPrefix)) {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("%w: %s", agentsession.ErrNoEntry, arg)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%s names %d entries; give more of it", arg, len(found))
}

func shortEntry(id string, n int) string {
	id = strings.TrimPrefix(id, agentsession.HashPrefix)
	return id[:min(len(id), n)]
}

// traceLine is a step on a line of its own, below the one it leads on from: what
// came in, and where from. All that others wrote is quoted.
func traceLine(st agentsession.TraceStep, held map[string]*agentsession.Session) string {
	parts := []string{strings.Repeat("  ", st.Depth) + "-"}
	add := func(s string) {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if st.Depth > 0 {
		// The words are shown once: where they were written, when that is known.
		what, words := "the session", ""
		if st.Entry != "" {
			what, words = traceEntry(held[st.From], st.Entry)
		}
		add(what)
		if st.Err != nil {
			add(words)
		}
		add(cmp.Or(traceEdges[st.Edge], st.Edge))
	}
	if l := st.Link; l != nil && l.URL != "" && st.Err != nil {
		add("the agent at " + traceQuote(l.URL))
		if l.Task != "" {
			add("task " + traceQuote(l.Task))
		}
		if l.Context != "" {
			add("context " + traceQuote(l.Context))
		}
	}
	if st.Session != "" {
		s := held[st.Session]
		at := "session " + view.CleanLine(st.Session)
		if name, ok := agentOf(s); ok {
			at = "the agent " + traceQuote(name) + "'s " + at
		}
		add(at)
		if s != nil && st.Point != "" && st.Err == nil {
			what, words := traceEntry(s, st.Point)
			parts[len(parts)-1] += ":"
			add(what)
			add(words)
		}
	}
	if st.Seen {
		add("(followed elsewhere in this list)")
	}
	if st.Err != nil {
		parts[len(parts)-1] += "."
		add("STOPS: " + view.CleanLine(strings.TrimPrefix(st.Err.Error(), "agentsession: ")))
	}
	return strings.Join(parts, " ")
}

// agentOf is the name of the agent dax made whose session s is.
func agentOf(s *agentsession.Session) (string, bool) {
	if s == nil {
		return "", false
	}
	name, _, _, ok := daxa2a.ParseSpawnID(s.Header().SpawnedBy)
	return name, ok
}

// traceEntry is what an entry is, with the beginning of its hash, by which it is
// traced in turn, and the beginning of the words it holds.
func traceEntry(s *agentsession.Session, id string) (what, words string) {
	at := " " + shortEntry(id, 12)
	e, ok := s.Entry(id)
	if !ok {
		return "entry" + at, ""
	}
	it, ok := e.(*agentsession.ItemEntry)
	if !ok {
		return e.EntryType() + at, ""
	}
	switch v := it.Item.(type) {
	case *openresponses.Message:
		what, words = "message", v.Text()
		if ev, ok := agenttool.EventOf(v); ok {
			what, words = "event", string(ev.Data)
		} else if v.Role == openresponses.RoleAssistant {
			what = "answer"
		}
	case *openresponses.FunctionCall:
		what, words = "call of "+view.CleanLine(v.Name), v.Arguments
	case *openresponses.FunctionCallOutput:
		what, words = "result", v.Output.String()
		if _, late := agentsession.LateOf(v); late {
			what = "late result"
		}
		for _, e := range s.Path(id) {
			if c, ok := e.(*agentsession.ItemEntry); ok {
				if c, ok := c.Item.(*openresponses.FunctionCall); ok && c.CallID == v.CallID {
					what += " of " + view.CleanLine(c.Name)
				}
			}
		}
	default:
		what = "item"
	}
	if words == "" {
		return what + at, ""
	}
	return what + at, traceQuote(words)
}

// traceQuote is the beginning of a text somebody else wrote, quoted, with what is
// not printable escaped.
func traceQuote(s string) string {
	const most = 100
	if r := []rune(s); len(r) > most {
		s = string(r[:most]) + "…"
	}
	return strconv.Quote(s)
}
