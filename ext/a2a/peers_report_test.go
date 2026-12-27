//go:build oldroute

package a2a_test

// dax-a2a's words for what a peer says while its task works, a further answer
// or a message (extension.Extension.FrameEvent): what it words and what it
// leaves to the session's frame.

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/agenttool"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// What a report says of itself in the header is bounded whatever its task
// and name are: the task is not among the words, which the session's
// header takes whole (the agent package's test reads them in its frame).
func TestAReportsHeaderWordsLeaveOutItsTask(t *testing.T) {
	long := strings.Repeat("\x1b\n", 200)
	data, err := json.Marshal(map[string]any{"agent": long, "task": "TASK" + long, "text": "x"})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := daxa2a.New(daxa2a.Options{}).FrameEvent(daxa2a.SendTool, agenttool.EventOccurrence{Name: a2atool.ArtifactEvent, Data: data})
	if !ok || got.About != "" || len(got.From) > 256 || strings.Contains(got.From+got.About, "TASK") {
		t.Errorf("worded = %v: From %q, About %q", ok, got.From, got.About)
	}
}

// A report's files and data are read by name, a line each, after its
// text, without ids; what a report does not say is left out.
func TestAReportsFilesAndData(t *testing.T) {
	ext := daxa2a.New(daxa2a.Options{})
	for _, c := range []struct{ name, text, artifacts, want string }{
		{"text parts alone", "done", `[{"artifact_id":"id-1","parts":[{"kind":"text","bytes":4}]}]`, "done"},
		{"a file by its URI", "done", `[{"artifact_id":"id-1","name":"out","parts":[{"kind":"text","bytes":4},{"kind":"file","media_type":"text/plain","name":"a.txt","uri":"https://files.example/a"}]}]`,
			"done\n" + `[file "a.txt": text/plain, https://files.example/a]`},
		{"a file by its size, under its artifact's name", "", `[{"artifact_id":"id-1","name":"picture","parts":[{"kind":"file","bytes":12}]}]`,
			`[file "picture": 12 bytes]`},
		{"a file with no name", "", `[{"artifact_id":"id-1","parts":[{"kind":"file","uri":"file:///a"}]}]`, `[file: file:///a]`},
		{"data", "", `[{"artifact_id":"id-1","name":"counts","parts":[{"kind":"data","data":{"red":2}}]}]`, `[data "counts": {"red":2}]`},
		{"data by its size", "", `[{"artifact_id":"id-1","parts":[{"kind":"data","bytes":5000}]}]`, `[data: 5000 bytes]`},
		{"parts left out", "cut", `[{"artifact_id":"id-1","name":"big","parts_omitted":3}]`, "cut\n" + `[files and data "big": 3 parts not shown]`},
		{"media type, URI and size", "", `[{"parts":[{"kind":"file","media_type":"image/png","name":"a.png","uri":"https://files.example/a b","bytes":12}]}]`,
			`[file "a.png": image/png, https://files.example/a b, 12 bytes]`},
		{"hostile", "", `[{"name":"a\"]\nb","parts":[{"kind":"file","media_type":"a\u001b[2J","uri":"x\ny\u202e"}]}]`,
			`[file "a\"]\nb": "a\x1b[2J", "x\ny\u202e"]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := `{"agent":"builder","task":"t-1","text":` + strconv.Quote(c.text) + `,"artifacts":` + c.artifacts + `}`
			got, ok := ext.FrameEvent(daxa2a.SendTool, agenttool.EventOccurrence{Name: a2atool.ArtifactEvent, Data: json.RawMessage(data)})
			if !ok || got.Text != c.want {
				t.Errorf("Text = %q (%v), want %q", got.Text, ok, c.want)
			}
		})
	}
}

func TestOnlyTheEventsOfASendAreWorded(t *testing.T) {
	ext := daxa2a.New(daxa2a.Options{})
	if !ext.EventConsent {
		t.Error("dax-a2a's rules do not consent to its peers' events")
	}
	const (
		data = `{"agent":"builder","task":"t-1","text":"one\ntwo"}`
		last = `{"agent":"builder","last":true,"task":"t-1","text":"one\ntwo"}`
	)
	for _, c := range []struct {
		name, tool, event, data string
		ok                      bool
	}{
		{"a report", daxa2a.SendTool, a2atool.ArtifactEvent, data, true},
		{"a report of a session before the events had kinds", daxa2a.SendTool, "agent.report", data, true},
		{"a message", daxa2a.SendTool, a2atool.MessageEvent, data, true},
		{"the last report of a configured peer's, of an earlier dax", daxa2a.SendTool, a2atool.ArtifactEvent, last, true},
		{"an agent's artifact", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, data, true},
		{"an agent's message", daxa2a.AgentSendTool, a2amcp.MessageEvent, data, true},
		{"an agent's last", daxa2a.AgentSendTool, a2amcp.ArtifactEvent, last, true},
		{"an agent's event of a peer's tool", daxa2a.SendTool, a2amcp.ArtifactEvent, data, false},
		{"a peer's event of an agent's tool", daxa2a.AgentSendTool, a2atool.ArtifactEvent, data, false},
		{"another tool's", daxa2a.ListTool, a2atool.ArtifactEvent, data, false},
		{"another event", daxa2a.SendTool, "other", data, false},
		{"not JSON", daxa2a.SendTool, a2atool.ArtifactEvent, "one two", false},
		{"not an object", daxa2a.SendTool, a2atool.ArtifactEvent, `"one two"`, false},
		{"text that is no string", daxa2a.SendTool, a2atool.ArtifactEvent, `{"agent":"builder","task":"t-1","text":2}`, false},
		{"no text", daxa2a.SendTool, a2atool.ArtifactEvent, `{"agent":"builder","task":"t-1"}`, false},
		{"no text, no file or data", daxa2a.SendTool, a2atool.ArtifactEvent, `{"agent":"builder","task":"t-1","artifacts":[{"parts":[{"kind":"text","bytes":1}]}]}`, false},
		{"no task", daxa2a.SendTool, a2atool.ArtifactEvent, `{"agent":"builder","text":"x"}`, false},
		{"no data", daxa2a.SendTool, a2atool.ArtifactEvent, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := ext.FrameEvent(c.tool, agenttool.EventOccurrence{Name: c.event, Data: json.RawMessage(c.data)})
			if ok != c.ok {
				t.Fatalf("worded = %v, want %v (%+v)", ok, c.ok, got)
			}
			if !ok {
				return
			}
			about, from := "", `the peer "builder"`
			if c.tool == daxa2a.AgentSendTool {
				about, from = `its task "t-1"`, `the agent "builder"`
			}
			switch c.name {
			case "an agent's last":
				about += "; the last you are told until you send to the task again: agent_read shows what it makes after this"
			case "a message":
				about = "a message it sent while it goes on working"
			case "an agent's message":
				about += "; a message it sent while it goes on working"
			}
			if got.Text != "one\ntwo" || got.About != about || got.From != from {
				t.Errorf("framed = %+v", got)
			}
			// The model is sent what a report always was: 16 KiB and a margin.
			if got.MaxBytes != 16<<10+4<<10 {
				t.Errorf("MaxBytes = %d, want 16 KiB of text and the margin", got.MaxBytes)
			}
		})
	}
}
