package agent

// A peer's report as the model reads it: dax-a2a's words for it in the
// event's header, after the header's own cut.

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

func TestAReportsEventHeaderIsWholeAsTheModelReadsIt(t *testing.T) {
	t.Parallel()
	s := &Session{frames: map[string]eventFramer{daxa2a.SendTool: daxa2a.New(daxa2a.Options{}).FrameEvent}}
	const uuid = "0192f1c4-7b2e-7c9a-9d51-3f6a2b8e4c10"
	const last = "; this call's last report: later answers come only with the task's result, and cancelling the task loses them"
	const cut = "; its text is cut to 16384 of 40000 bytes"
	const message = "; a message it sent while it goes on working"
	long := strings.Repeat("é", 500)
	for _, c := range []struct {
		name, agent, task string
		last, cut         bool
	}{
		{"plain", "builder", uuid, false, false},
		{"last", "builder", uuid, true, false},
		{"cut", "builder", uuid, false, true},
		{"last and cut, the longest name", strings.Repeat("n", 64), uuid, true, true},
		{"a hostile name and task", hostileID, hostileID, true, true},
		{"long ones", long, long, true, true},
		{"a long hostile name", strings.Repeat("\x1b\"\n", 100), uuid, true, true},
	} {
		// A further answer, a message, and the name both had in sessions of
		// before they had kinds.
		for _, name := range []string{a2atool.ArtifactEvent, a2atool.MessageEvent, "agent.report"} {
			t.Run(name+", "+c.name, func(t *testing.T) {
				report := map[string]any{"agent": c.agent, "task": c.task, "text": "x", "last": c.last}
				if c.cut {
					report["text_cut"] = map[string]int{"shown_bytes": 16384, "of_bytes": 40000}
				}
				data, err := json.Marshal(report)
				if err != nil {
					t.Fatal(err)
				}
				item, err := s.frameEvent(agentturn.DeliveredEvent{
					Origin: agentturn.EventOrigin{Tool: daxa2a.SendTool, CallID: "c1", TaskID: c.task},
					Event: agenttool.EventOccurrence{ID: c.task + "/report/1", Name: name, Cause: "c1",
						Time: time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC), Data: data},
					Trigger: agentturn.Trigger{Kind: agentturn.TriggerToolEvent, Source: "tool:" + daxa2a.SendTool, Ref: "c1"},
				})
				if err != nil {
					t.Fatal(err)
				}
				read, _ := agentturn.Unhide(item)
				text := read.(*openresponses.Message).Text()
				header, _, _ := strings.Cut(text, "\n")
				want := `[Event from the peer "", task "", at 2026-11-25T10:00:00Z`
				if name == a2atool.MessageEvent {
					want += message
				}
				if c.last {
					want += last
				}
				if c.cut {
					want += cut
				}
				want += "]"
				// Nothing was cut from it, and no quote is left open.
				if bare := quotedValue.ReplaceAllString(header, `""`); bare != want {
					t.Errorf("header outside its quotes = %q, want %q\n%s", bare, want, header)
				}
				if c.task == uuid && !strings.Contains(header, `task "`+uuid+`"`) {
					t.Errorf("the header does not name the task: %s", header)
				}
				named, _, _ := strings.Cut(strings.TrimPrefix(header, "[Event from the peer "), ", task ")
				// The frame puts a space in a marker, so spaces do not count.
				unspaced := func(s string) string { return strings.ReplaceAll(s, " ", "") }
				v, err := strconv.Unquote(named)
				if err != nil || v == "" || len(unspaced(v)) > 64 || !strings.HasPrefix(unspaced(c.agent), unspaced(v)) || !utf8.ValidString(v) {
					t.Errorf("name %q (%v)", v, err)
				}
				if c.agent == "builder" && !strings.HasPrefix(header, `[Event from the peer "builder", task "`) {
					t.Errorf("the header does not name the peer: %s", header)
				}
				if n := strings.Count(text, eventOpen) + strings.Count(text, eventClose); n != 2 {
					t.Errorf("%d markers, want the frame's two:\n%s", n, text)
				}
			})
		}
	}
}
