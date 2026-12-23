package agent

// A peer's report as the model reads it: dax-a2a's words for it in the
// event's header, after the header's own cut.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

func TestAReportsEventHeaderIsWholeAsTheModelReadsIt(t *testing.T) {
	s := &Session{frames: map[string]eventFramer{daxa2a.SendTool: daxa2a.New(daxa2a.Options{}).FrameEvent}}
	const uuid = "0192f1c4-7b2e-7c9a-9d51-3f6a2b8e4c10"
	const last = "this call's last report: later answers come only with the task's result, and cancelling the task loses them; "
	const cut = "its text is cut to 16384 of 40000 bytes; "
	long := strings.Repeat("é", 500)
	for _, c := range []struct {
		name, agent, task string
		// named says the event's ID names the task, as tools/a2a's does.
		named bool
	}{
		{"a name and a UUID", "builder", uuid, true},
		{"the longest name", strings.Repeat("n", 64), uuid, true},
		{"a hostile name and task", hostileID, hostileID, true},
		{"long ones", long, long, true},
		{"no ID to name the task", "builder", uuid, false},
		{"no ID, hostile and long", hostileID + long, hostileID + long, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			data, err := json.Marshal(map[string]any{"agent": c.agent, "task": c.task, "text": "x", "last": true,
				"text_cut": map[string]int{"shown_bytes": 16384, "of_bytes": 40000}})
			if err != nil {
				t.Fatal(err)
			}
			ev := agenttool.EventOccurrence{Name: a2atool.ReportEvent, Data: data}
			if c.named {
				ev.ID = c.task + "/report/1"
			}
			item, err := s.frameEvent(agentturn.DeliveredEvent{
				Origin:  agentturn.EventOrigin{Tool: daxa2a.SendTool, CallID: "c1", TaskID: c.task},
				Event:   ev,
				Trigger: agentturn.Trigger{Kind: agentturn.TriggerToolEvent, Source: "tool:" + daxa2a.SendTool, Ref: "c1"},
			})
			if err != nil {
				t.Fatal(err)
			}
			read, _ := agentturn.Unhide(item)
			header, _, _ := strings.Cut(read.(*openresponses.Message).Text(), "\n")
			bare := quotedValue.ReplaceAllString(header, `""`)
			want := `[Event from tool "", call "", task "": type ""`
			if c.named {
				want += `, id ""`
			}
			want += "; " + last + cut + `a further answer of the agent ""`
			if !c.named {
				want += `, on its task ""`
			}
			want += "]"
			// Nothing was cut from it, and no quote is left open.
			if bare != want {
				t.Errorf("header outside its quotes = %q, want %q\n%s", bare, want, header)
			}
			if c.named && c.task == uuid && !strings.Contains(header, `id "`+uuid+`/report/1"`) {
				t.Errorf("the header does not name the task: %s", header)
			}
			if !c.named && c.task == uuid && !strings.Contains(header, `the agent "builder", on its task "`+uuid+`"]`) {
				t.Errorf("the header cut a name or a task that fit: %s", header)
			}
		})
	}
}
