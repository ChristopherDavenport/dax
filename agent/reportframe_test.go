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

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

func TestAReportsEventHeaderIsWholeAsTheModelReadsIt(t *testing.T) {
	frame := daxa2a.New(daxa2a.Options{}).FrameEvent
	s := &Session{frames: map[string]eventFramer{daxa2a.SendTool: frame, daxa2a.AgentSendTool: frame}}
	const uuid = "0192f1c4-7b2e-7c9a-9d51-3f6a2b8e4c10"
	const message = "; a message it sent while it goes on working"
	// A further answer and a message, and the name both had in sessions of
	// before they had kinds. An earlier dax marked a peer's last, of a task that
	// is over since: nothing is said of it.
	routes := []struct{ tool, event, who, about, last, cut string }{
		{daxa2a.SendTool, a2atool.ArtifactEvent, "peer", "", "", "; its text is cut to 16384 of 40000 bytes"},
		{daxa2a.SendTool, a2atool.MessageEvent, "peer", message, "", "; its text is cut to 16384 of 40000 bytes"},
		{daxa2a.SendTool, "agent.report", "peer", "", "", "; its text is cut to 16384 of 40000 bytes"},
		{daxa2a.AgentSendTool, a2amcp.ArtifactEvent, "agent", `; its task ""`,
			"; the last you are told until you send to the task again: agent_read shows what it makes after this",
			`; the artifact "", 40000 bytes, is too large for here: agent_read shows it`},
		{daxa2a.AgentSendTool, a2amcp.MessageEvent, "agent", `; its task ""` + message,
			"; the last you are told until you send to the task again: agent_read shows what it makes after this",
			"; what it said, 40000 bytes, is too large for here: the task's result has it"},
	}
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
		for _, r := range routes {
			t.Run(r.tool+" "+r.event+", "+c.name, func(t *testing.T) {
				report := map[string]any{"agent": c.agent, "task": c.task, "artifact": c.task, "text": "x", "last": c.last}
				if c.cut && r.tool == daxa2a.AgentSendTool {
					report["text"], report["omitted_bytes"] = "", 40000
				} else if c.cut {
					report["text_cut"] = map[string]int{"shown_bytes": 16384, "of_bytes": 40000}
				}
				data, err := json.Marshal(report)
				if err != nil {
					t.Fatal(err)
				}
				item, err := s.frameEvent(agentturn.DeliveredEvent{
					Origin: agentturn.EventOrigin{Tool: r.tool, CallID: "c1", TaskID: c.task},
					Event: agenttool.EventOccurrence{ID: c.task + "/report/1", Name: r.event, Cause: "c1",
						Time: time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC), Data: data},
					Trigger: agentturn.Trigger{Kind: agentturn.TriggerToolEvent, Source: "tool:" + r.tool, Ref: "c1"},
				})
				if err != nil {
					t.Fatal(err)
				}
				read, _ := agentturn.Unhide(item)
				text := read.(*openresponses.Message).Text()
				header, _, _ := strings.Cut(text, "\n")
				want := "[Event from the " + r.who + ` "", task "", at 2026-11-25T10:00:00Z` + r.about
				if c.last {
					want += r.last
				}
				if c.cut {
					want += r.cut
				}
				want += "]"
				// Nothing was cut from it, and no quote is left open.
				if bare := quotedValue.ReplaceAllString(header, `""`); bare != want {
					t.Errorf("header outside its quotes = %q, want %q\n%s", bare, want, header)
				}
				if c.task == uuid && !strings.Contains(header, `task "`+uuid+`"`) {
					t.Errorf("the header does not name the task: %s", header)
				}
				named, _, _ := strings.Cut(strings.TrimPrefix(header, "[Event from the "+r.who+" "), ", task ")
				// The frame puts a space in a marker, so spaces do not count.
				unspaced := func(s string) string { return strings.ReplaceAll(s, " ", "") }
				v, err := strconv.Unquote(named)
				if err != nil || v == "" || len(unspaced(v)) > 64 || !strings.HasPrefix(unspaced(c.agent), unspaced(v)) || !utf8.ValidString(v) {
					t.Errorf("name %q (%v)", v, err)
				}
				if c.agent == "builder" && !strings.HasPrefix(header, "[Event from the "+r.who+` "builder", task "`) {
					t.Errorf("the header does not name the "+r.who+": %s", header)
				}
				if n := strings.Count(text, eventOpen) + strings.Count(text, eventClose); n != 2 {
					t.Errorf("%d markers, want the frame's two:\n%s", n, text)
				}
			})
		}
	}
}
