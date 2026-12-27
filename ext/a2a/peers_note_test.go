//go:build oldroute

package a2a_test

// The main agent's background note.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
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

// With a created peer held on a background command, the note the main
// agent's next run starts with names the peer's task, and the peer's
// command as the peer's; a process the main agent starts itself is in the
// note after.
func TestTheMainAgentIsNotToldAPeersProcessIsItsOwn(t *testing.T) {
	const peers, own = "sleep 35.7349", "sleep 36.8451"
	model := &heldScript{command: peers}
	model.calls = [][2]string{creating(), {daxa2a.SendTool, `{"peer":"builder","input":"go"}`}}
	sess := heldSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	heard(t, ctx, sess)
	if n := len(sess.Agent().Tasks()); n != 1 {
		t.Fatalf("the main agent holds %d tasks, want the call's", n)
	}
	if !running(peers) {
		t.Fatalf("the peer's command is not running")
	}
	t.Logf("listening, peer held: %+v", sess.Listening())

	model.add("background", `{"action":"start","command":"`+own+`"}`)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("start yours"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the second run: %+v, %v", end, err)
	}
	for i, o := range outputs(end) {
		t.Logf("second run output %d: %q", i, o)
	}
	t.Logf("listening, both running: %+v", sess.Listening())
	end, err = agent.Drive(ctx, sess, accepting(t), openresponses.UserText("what now"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the third run: %+v, %v", end, err)
	}
	notes := notesIn(model.lastMainRequest())
	for i, n := range notes {
		t.Logf("note %d, verbatim:\n%s", i, n)
	}
	if len(notes) != 2 {
		t.Fatalf("the main agent was told %d notes, want one as the second run started and one as the third did", len(notes))
	}
	for i, n := range notes {
		if strings.Count(n, peers) != 1 || !strings.Contains(lineOf(n, peers), "(started by the peer builder)") {
			t.Errorf("note %d does not name the peer's command once, as the peer's: %q", i, n)
		}
		if strings.Contains(lineOf(n, `"builder/main"`), "started by") {
			t.Errorf("note %d says the main agent's own call is another's: %q", i, n)
		}
		if !strings.Contains(n, "- "+daxa2a.SendTool+" ") || !strings.Contains(n, `"builder/main"`) {
			t.Errorf("note %d does not name the peer's task: %q", i, n)
		}
	}
	if strings.Contains(notes[0], own) {
		t.Errorf("the first note holds the main agent's command before it was started: %q", notes[0])
	}
	if !strings.Contains(notes[1], "- background ") || !strings.Contains(notes[1], own) {
		t.Errorf("the second note does not list the main agent's own process: %q", notes[1])
	}
}
