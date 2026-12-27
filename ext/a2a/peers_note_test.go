package a2a_test

// The main agent's background note.

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// notesIn are the background notes in a request's input as mainReqs
// renders it: each the head line and the "- " lines after it.
func notesIn(req string) []string {
	var notes []string
	open := false
	for _, line := range strings.Split(req, "\n") {
		switch {
		case strings.Contains(line, "[Background, still running]"):
			notes = append(notes, line)
			open = true
		case open && strings.HasPrefix(line, "- "):
			notes[len(notes)-1] += "\n" + line
		default:
			open = false
		}
	}
	return notes
}

// lineWith is the line of note that holds text.
func lineWith(note, text string) string {
	for line := range strings.SplitSeq(note, "\n") {
		if strings.Contains(line, text) {
			return line
		}
	}
	return ""
}

// With a made agent held on a background command, the note the main agent's next
// run starts with names the agent's task, and the agent's command as the agent's;
// a process the main agent starts itself is in the note after.
func TestTheMainAgentIsNotToldAPeersProcessIsItsOwn(t *testing.T) {
	t.Parallel()
	const peers, own = "sleep 35.7349", "sleep 36.8451"
	model := &procScript{starts: []string{peers}, calls: mainCalls()}
	sess := procSession(t, model, false)
	ctx, _ := startPeerWork(t, sess, model)
	id := one(t, sess.Agent().Tasks()).ID()
	model.add("background", `{"action":"start","command":"`+own+`"}`)
	for _, say := range []string{"start yours", "what now"} {
		if end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText(say)); err != nil || end.Reason != agentturn.ReasonDone {
			t.Fatalf("%s: %+v, %v", say, end, err)
		}
	}
	model.mu.Lock()
	notes := notesIn(model.mainReqs[len(model.mainReqs)-1])
	model.mu.Unlock()
	if len(notes) != 2 {
		t.Fatalf("the main agent was told the notes %q, want one as the second run started and one as the third did", notes)
	}
	for i, n := range notes {
		if strings.Count(n, peers) != 1 || !strings.Contains(lineWith(n, peers), "(started by the agent builder)") {
			t.Errorf("note %d does not name the agent's command once, as the agent's: %q", i, n)
		}
		if line := lineWith(n, id); !strings.HasPrefix(line, "- "+daxa2a.AgentSendTool+" ") || strings.Contains(line, "started by") {
			t.Errorf("note %d does not name the main agent's own task: %q", i, n)
		}
	}
	if strings.Contains(notes[0], own) {
		t.Errorf("the first note holds the main agent's command before it was started: %q", notes[0])
	}
	if !strings.Contains(notes[1], "- background ") || !strings.Contains(notes[1], own) {
		t.Errorf("the second note does not list the main agent's own process: %q", notes[1])
	}
}
