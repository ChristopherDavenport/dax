package a2a_test

import (
	"encoding/json"
	"strings"
	"testing"

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/agenttool"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// What a report says of itself in the header is bounded, and on one line,
// whatever its task and name are.
func TestAReportsHeaderWordsAreBounded(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("\x1b\n", 200)
	data, err := json.Marshal(map[string]any{"agent": long, "task": "TASK" + long, "text": "x"})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := daxa2a.New(daxa2a.Options{}).FrameEvent(daxa2a.AgentSendTool, agenttool.EventOccurrence{Name: a2amcp.ArtifactEvent, Data: data})
	if !ok || len(got.From) > 256 || len(got.About) > 256 || strings.ContainsAny(got.From+got.About, "\x1b\n") {
		t.Errorf("worded = %v: From %q, About %q", ok, got.From, got.About)
	}
}

// Of the events a call is told, those of a2a-mcp's of an agent_send are worded by
// dax-a2a; any other, an older dax's report of peer_send too, is left to the
// session's own frame.
func TestOnlyTheEventsOfASendAreWorded(t *testing.T) {
	t.Parallel()
	ext := daxa2a.New(daxa2a.Options{})
	if !ext.EventConsent {
		t.Error("dax-a2a's rules do not consent to its agents' events")
	}
	const data = `{"agent":"builder","task":"t-1","text":"one\ntwo"}`
	for _, c := range []struct {
		name, tool, event, data string
		about                   string // "" is not worded
	}{
		{"an artifact", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, data, `its task "t-1"`},
		{"a message", daxa2a.AgentSendTool, a2amcp.MessageEvent, data, `its task "t-1"; a message it sent while it goes on working`},
		{"the last", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, `{"agent":"builder","last":true,"task":"t-1","text":"one\ntwo"}`,
			`its task "t-1"; the last you are told until you send to the task again: agent_read shows what it makes after this`},
		{"an older dax's report", "peer_send", "artifact", data, ""},
		{"a report of a session before the events had kinds", "peer_send", "agent.report", data, ""},
		{"an agent's event of an older tool", "peer_send", a2amcp.ArtifactEvent, data, ""},
		{"another tool's", daxa2a.AgentsTool, a2amcp.ArtifactEvent, data, ""},
		{"another event", daxa2a.AgentSendTool, "other", data, ""},
		{"not JSON", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, "one two", ""},
		{"not an object", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, `"one two"`, ""},
		{"text that is no string", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, `{"agent":"builder","task":"t-1","text":2}`, ""},
		{"no text", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, `{"agent":"builder","task":"t-1"}`, ""},
		{"no task", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, `{"agent":"builder","text":"x"}`, ""},
		{"no agent", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, `{"task":"t-1","text":"x"}`, ""},
		{"no data", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := ext.FrameEvent(c.tool, agenttool.EventOccurrence{Name: c.event, Data: json.RawMessage(c.data)})
			if ok != (c.about != "") {
				t.Fatalf("worded = %v (%+v)", ok, got)
			}
			// The model is sent 16 KiB of text and a margin.
			if ok && (got.Text != "one\ntwo" || got.About != c.about || got.From != `the agent "builder"` || got.MaxBytes != 16<<10+4<<10) {
				t.Errorf("framed = %+v", got)
			}
		})
	}
}
