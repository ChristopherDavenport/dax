package coding

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// dax-coding registers its background processes as work in motion when
// the session gives it InMotion: a started process is listed until it is
// stopped, and nothing is registered without it.
func TestDaxCodingListsItsRunningProcesses(t *testing.T) {
	ws, files := local(t, t.TempDir())
	var lists []func() []extension.Moving
	env := extension.ToolEnv{Workspace: ws, Files: files, InMotion: func(l func() []extension.Moving) { lists = append(lists, l) }}
	var bg agenttool.Tool
	for _, tl := range New(0).Tools(env) {
		if tl.Name() == "background" {
			bg = tl
		}
	}
	if bg == nil || len(lists) != 1 {
		t.Fatalf("background tool %v, %d list(s) registered", bg != nil, len(lists))
	}
	if c, ok := bg.(interface{ Close() error }); ok {
		t.Cleanup(func() { c.Close() })
	}
	run := func(args string) {
		t.Helper()
		if _, err := bg.Execute(t.Context(), agenttool.Call{ID: "call_1", Args: json.RawMessage(args)}); err != nil {
			t.Fatal(err)
		}
	}
	if got := lists[0](); got != nil {
		t.Errorf("idle = %+v", got)
	}
	before := time.Now()
	run(`{"action":"start","command":"sleep 30"}`)
	got := lists[0]()
	if len(got) != 1 || got[0].Kind != "process" || got[0].ID != "1" || got[0].What != "sleep 30" || got[0].State != "running" || got[0].Started.Before(before.Add(-time.Second)) {
		t.Fatalf("running = %+v", got)
	}
	run(`{"action":"stop","id":1}`)
	deadline := time.Now().Add(10 * time.Second)
	for len(lists[0]()) != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := lists[0](); got != nil {
		t.Errorf("after stop = %+v", got)
	}

	lists = nil
	New(0).Tools(extension.ToolEnv{Workspace: ws, Files: files})
	if lists != nil {
		t.Errorf("registered without InMotion")
	}
}
