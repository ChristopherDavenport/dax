package toolrender

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"
)

// A peer's call shows its request, the start of the answer, and the
// question of a call that ended asking for more input, from what the tool a
// configured agent was until v0.0.71 (agentturn's tools/a2a) wrote.
func TestAPeersCallShowsItsRequestAndAnswer(t *testing.T) {
	rs := Peers("painter", "reviewer")
	if rs["painter"] == nil || rs["reviewer"] == nil || len(rs) != 12 {
		t.Fatalf("renderers %v", rs)
	}
	r := rs["painter"]
	called := func(args, output string) view.Call {
		return view.Call{CallID: "call_1", Name: "painter", Args: args, State: view.CallEnded, Output: output, Committed: true}
	}

	c := called(`{"input":"Paint the fence.\nUse white."}`, "Painted the fence.\n\nTwo coats, white.")
	if got, want := head(r, c), "Paint the fence."; got != want {
		t.Errorf("head %q, want %q", got, want)
	}
	if got, want := drawn(r.Body(c, false)), []string{"Painted the fence.", "Two coats, white."}; !slices.Equal(got, want) {
		t.Errorf("answer %q, want %q", got, want)
	}
	running := c
	running.State, running.Output = view.CallRunning, ""
	if got := drawn(r.Body(running, false)); got != nil {
		t.Errorf("a running call has a body: %q", got)
	}

	asked := called(`{"input":"ask"}`, "[agent \"Painter\" ended its turn waiting for a reply. To reply, call painter again with your reply as the input. What it said follows, each line marked \"  | \".]\n  | Which colour?\n  | White or green.")
	if got, want := drawn(r.Body(asked, false)), []string{"asks: Which colour?", "… 1 more line (ctrl+o)"}; !slices.Equal(got, want) {
		t.Errorf("collapsed question %q, want %q (output %q)", got, want, asked.Output)
	}
	if got, want := drawn(r.Body(asked, true)), []string{"asks: Which colour?", "White or green."}; !slices.Equal(got, want) {
		t.Errorf("expanded question %q, want %q", got, want)
	}

	failed := view.Call{Name: "painter", Args: `{"input":"x"}`, State: view.CallEnded, Output: `Error: agent "Painter" could not be reached: connection refused`}
	if got, want := drawn(r.Body(failed, false)), []string{`agent "Painter" could not be reached: connection refused`}; !slices.Equal(got, want) {
		t.Errorf("failure %q, want %q", got, want)
	}
	if got := head(r, view.Call{Name: "painter", Args: `{"query":"x"}`}); got != "(declined)" {
		t.Errorf("a call of another shape: %q", got)
	}
}
