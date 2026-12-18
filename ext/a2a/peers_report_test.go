package a2a_test

// dax-a2a's words for a held peer's further answer
// (extension.Extension.FrameEvent): what it words and what it leaves to
// the session's frame.

import (
	"encoding/json"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

func TestOnlyAPeerSendReportIsWorded(t *testing.T) {
	ext := daxa2a.New(daxa2a.Options{})
	if !ext.EventConsent {
		t.Error("dax-a2a's rules do not consent to its peers' events")
	}
	const data = `{"agent":"builder","task":"t-1","text":"one\ntwo"}`
	for _, c := range []struct {
		name, tool, event, data string
		ok                      bool
	}{
		{"a report", daxa2a.SendTool, a2atool.ReportEvent, data, true},
		{"the last report", daxa2a.SendTool, a2atool.ReportEvent, `{"agent":"builder","last":true,"task":"t-1","text":"one\ntwo"}`, true},
		{"another tool's", daxa2a.ListTool, a2atool.ReportEvent, data, false},
		{"another event", daxa2a.SendTool, "other", data, false},
		{"not JSON", daxa2a.SendTool, a2atool.ReportEvent, "one two", false},
		{"not an object", daxa2a.SendTool, a2atool.ReportEvent, `"one two"`, false},
		{"text that is no string", daxa2a.SendTool, a2atool.ReportEvent, `{"agent":"builder","task":"t-1","text":2}`, false},
		{"no text", daxa2a.SendTool, a2atool.ReportEvent, `{"agent":"builder","task":"t-1"}`, false},
		{"no task", daxa2a.SendTool, a2atool.ReportEvent, `{"agent":"builder","text":"x"}`, false},
		{"no data", daxa2a.SendTool, a2atool.ReportEvent, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := ext.FrameEvent(c.tool, agenttool.EventOccurrence{Name: c.event, Data: json.RawMessage(c.data)})
			if ok != c.ok {
				t.Fatalf("worded = %v, want %v (%+v)", ok, c.ok, got)
			}
			if !ok {
				return
			}
			about := `a further answer of the agent "builder", on its task "t-1"`
			if c.name == "the last report" {
				about = "this call's last report: later answers come only with the task's result, and cancelling the task loses them; " + about
			}
			if got.Text != "one\ntwo" || got.About != about {
				t.Errorf("framed = %+v", got)
			}
			// The model is sent what a report always was: 16 KiB and a margin.
			if got.MaxBytes != 16<<10+4<<10 {
				t.Errorf("MaxBytes = %d, want 16 KiB of text and the margin", got.MaxBytes)
			}
		})
	}
}
