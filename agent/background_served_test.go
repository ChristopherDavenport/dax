package agent

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
)

// noteKeeper is its model, keeping the background notes of the last
// request's input.
type noteKeeper struct {
	openresponses.Streamer
	mu    sync.Mutex
	notes []string
}

func (m *noteKeeper) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var notes []string
	for _, it := range sentInput(req) {
		if t := noteText(it); t != "" {
			notes = append(notes, t)
		}
	}
	m.mu.Lock()
	m.notes = notes
	m.mu.Unlock()
	return m.Streamer.CreateStream(ctx, req, sink)
}

func (m *noteKeeper) told() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.notes
}

// A background command of a tool the executor serves, over MCP, is in the
// note as one of this process's is: the note is made from the agent's
// tasks, whoever runs them.
func TestTheNoteListsABackgroundCommandOfAServedTool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	box := newRemoteBox(t)
	ex, _ := box.dial(t)
	model := &noteKeeper{Streamer: &byOutputs{steps: []func([]string) [2]string{
		func([]string) [2]string {
			return [2]string{"background", `{"action":"start","command":"sleep 30"}`}
		},
	}}}
	s, err := New(ctx, remoteOptions(t, model, ex))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	allow := func(*openresponses.FunctionCall, string) bool { return true }
	for _, text := range []string{"start it", "what runs"} {
		if _, err := promptOn(ctx, s, text, allow); err != nil {
			t.Fatal(err)
		}
	}
	id := servedTaskID(outputs(s)[0])
	if id == "" {
		t.Fatalf("the start names no task: %q", outputs(s))
	}
	notes := model.told()
	line := regexp.MustCompile(`^- ` + regexp.QuoteMeta(id[len(id)-8:]) + ` "sleep 30" since \d\d:\d\d:\d\d$`)
	if len(notes) != 1 {
		t.Fatalf("notes = %q, want one", notes)
	}
	if lines := strings.Split(notes[0], "\n"); len(lines) != 2 || lines[0] != noteHead || !line.MatchString(lines[1]) {
		t.Errorf("note = %q, want the served command's line", notes[0])
	}
}
