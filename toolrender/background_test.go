package toolrender

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"
)

func TestBackgroundListShowsItsProcessesAsATable(t *testing.T) {
	rs := Renderers("")
	list := func(state view.CallState, out string) view.Call {
		return view.Call{Name: "background", State: state, Args: `{"action":"list"}`, Output: out}
	}
	if got, want := head(rs["background"], list(view.CallEnded, "")), "background list"; got != want {
		t.Errorf("list head %q, want %q", got, want)
	}
	out := "[1] running for 3s: npm run dev\n[2] exited 0: go test ./..."
	want := []string{"1  running for 3s  npm run dev", "2  exited 0" + strings.Repeat(" ", 8) + "go test ./..."}
	if got := drawn(rs["background"].Body(list(view.CallEnded, out), false)); !slices.Equal(got, want) {
		t.Errorf("list body %q, want %q", got, want)
	}
	if got, want := drawn(rs["background"].Body(list(view.CallEnded, "no processes"), false)), []string{"no processes"}; !slices.Equal(got, want) {
		t.Errorf("empty list %q, want %q", got, want)
	}
	if got := drawn(rs["background"].Body(list(view.CallRunning, ""), false)); got != nil {
		t.Errorf("a running list drawn: %q", got)
	}
	if got := drawn(rs["background"].Body(list(view.CallEnded, "something the tool did not write"), false)); got != nil {
		t.Errorf("an unknown list drawn: %q", got)
	}
}

func TestBackgroundOutputShowsItsCommandAndBytesRead(t *testing.T) {
	rs := Renderers("")
	args := `{"action":"output","id":1}`
	running := view.Call{Name: "background", State: view.CallRunning, Args: args}
	if got, want := head(rs["background"], running), "background output 1"; got != want {
		t.Errorf("running output head %q, want %q", got, want)
	}
	ended := view.Call{Name: "background", State: view.CallEnded, Args: args,
		Output: "[1] running for 3s: npm run dev\nserving on :3000\nrebuilt in 40ms"}
	if got, want := head(rs["background"], ended), "background output 1 · npm run dev (32 bytes)"; got != want {
		t.Errorf("output head %q, want %q", got, want)
	}
	if got, want := drawn(rs["background"].Body(ended, false)), []string{"running for 3s", "serving on :3000", "rebuilt in 40ms"}; !slices.Equal(got, want) {
		t.Errorf("output body %q, want %q", got, want)
	}
	none := view.Call{Name: "background", State: view.CallEnded, Args: args,
		Output: "[1] running for 3s: npm run dev\n[no new output]"}
	if got, want := head(rs["background"], none), "background output 1 · npm run dev (0 bytes)"; got != want {
		t.Errorf("no-output head %q, want %q", got, want)
	}
	if got, want := drawn(rs["background"].Body(none, false)), []string{"running for 3s", "no new output"}; !slices.Equal(got, want) {
		t.Errorf("no-output body %q, want %q", got, want)
	}
}

func TestBackgroundOutputCountsWhatWasLeftOut(t *testing.T) {
	rs := Renderers("")
	c := view.Call{Name: "background", State: view.CallEnded, Args: `{"action":"output","id":2}`,
		Output: "[2] exited 2: make test\n[1024 bytes of new output left out; the last 6 follow]\nFAILED"}
	if got, want := head(rs["background"], c), "background output 2 · make test (1030 bytes)"; got != want {
		t.Errorf("cut head %q, want %q", got, want)
	}
	if got, want := drawn(rs["background"].Body(c, false)), []string{"exited 2", "… 1024 bytes left out", "FAILED"}; !slices.Equal(got, want) {
		t.Errorf("cut body %q, want %q", got, want)
	}
}

// Collapsed, an output shows its newest lines; expanded, all of them.
func TestBackgroundOutputCollapsedShowsTheNewest(t *testing.T) {
	rs := Renderers("")
	c := view.Call{Name: "background", State: view.CallEnded, Args: `{"action":"output","id":1}`,
		Output: "[1] running for 3s: tail -f log\na\nb\nc\nd\ne"}
	if got, want := drawn(rs["background"].Body(c, false)), []string{"running for 3s", "… 2 more lines (ctrl+o)", "c", "d", "e"}; !slices.Equal(got, want) {
		t.Errorf("collapsed output %q, want %q", got, want)
	}
	if got, want := drawn(rs["background"].Body(c, true)), []string{"running for 3s", "a", "b", "c", "d", "e"}; !slices.Equal(got, want) {
		t.Errorf("expanded output %q, want %q", got, want)
	}
}

func TestBackgroundStopShowsWhatItReturned(t *testing.T) {
	rs := Renderers("")
	args := `{"action":"stop","id":1}`
	ended := view.Call{Name: "background", State: view.CallEnded, Args: args,
		Output: "[1] exited 0: sleep 9\nbye"}
	if got, want := head(rs["background"], ended), "background stop 1 · sleep 9 (3 bytes)"; got != want {
		t.Errorf("stop head %q, want %q", got, want)
	}
	if got, want := drawn(rs["background"].Body(ended, false)), []string{"exited 0", "bye"}; !slices.Equal(got, want) {
		t.Errorf("stop body %q, want %q", got, want)
	}
	// A stop the workspace did not confirm keeps its note last.
	unended := view.Call{Name: "background", State: view.CallEnded, Args: args,
		Output: "[1] running for 1s: sleep 9\n[no new output]\n[stopped, but the workspace did not say it ended]"}
	if got, want := drawn(rs["background"].Body(unended, false)), []string{"running for 1s", "no new output", "[stopped, but the workspace did not say it ended]"}; !slices.Equal(got, want) {
		t.Errorf("unended stop %q, want %q", got, want)
	}
}

// A wait is drawn as an output is; one whose time passed keeps its
// still-running note last.
func TestBackgroundWaitShowsWhatItReturned(t *testing.T) {
	rs := Renderers("")
	args := `{"action":"wait","id":3,"timeout_seconds":90}`
	running := view.Call{Name: "background", State: view.CallRunning, Args: args}
	if got, want := head(rs["background"], running), "background wait 3"; got != want {
		t.Errorf("running wait head %q, want %q", got, want)
	}
	ended := view.Call{Name: "background", State: view.CallEnded, Args: args,
		Output: "[3] exited 0: make release\ntagged v1"}
	if got, want := head(rs["background"], ended), "background wait 3 · make release (9 bytes)"; got != want {
		t.Errorf("wait head %q, want %q", got, want)
	}
	if got, want := drawn(rs["background"].Body(ended, false)), []string{"exited 0", "tagged v1"}; !slices.Equal(got, want) {
		t.Errorf("wait body %q, want %q", got, want)
	}
	note := "[still running after 90s; its end comes to you as a message, or wait again]"
	timedOut := view.Call{Name: "background", State: view.CallEnded, Args: args,
		Output: "[3] running for 1m30s: make release\n[no new output]\n" + note}
	if got, want := head(rs["background"], timedOut), "background wait 3 · make release (0 bytes)"; got != want {
		t.Errorf("timed-out wait head %q, want %q", got, want)
	}
	if got, want := drawn(rs["background"].Body(timedOut, false)), []string{"running for 1m30s", "no new output", note}; !slices.Equal(got, want) {
		t.Errorf("timed-out wait %q, want %q", got, want)
	}
}

func TestBackgroundFailedProcessCallShowsItsError(t *testing.T) {
	rs := Renderers("")
	failed := view.Call{Name: "background", State: view.CallEnded, Args: `{"action":"output","id":7}`,
		Output: "Error: no process 7; list them with action list"}
	if got, want := drawn(rs["background"].Body(failed, false)), []string{"no process 7; list them with action list"}; !slices.Equal(got, want) {
		t.Errorf("failed output %q, want %q", got, want)
	}
}
