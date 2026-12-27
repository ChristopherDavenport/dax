//go:build oldroute

package a2a_test

// A resumed session's created peers are built when they are sent to.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// A session resumed with several created peers on its record builds the
// one that is sent to alone: peers lists the others as not built, and a
// peer that cannot be built is reported lost at the send, and then in
// the listing.
func TestAResumedSessionBuildsOnlyThePeersSentTo(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	first, err := agent.New(t.Context(), peerOptions(&peerScript{}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	if end, err := driven(t, ctx, first, agent.Rules{}, openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		first.Close()
		t.Fatalf("the first session's run: %+v, %v", end, err)
	}
	for i := range 5 {
		def := daxa2a.Definition{Name: fmt.Sprintf("p%d", i), Description: fmt.Sprintf("works on part %d", i),
			Instructions: "You are the " + peerMarker + " p.", ResolvedModel: "scripted"}
		if _, err := first.Recorder().Annotate(ctx, daxa2a.PeerNS, def); err != nil {
			first.Close()
			t.Fatal(err)
		}
	}
	gone := daxa2a.Definition{Name: "gone", Description: "needs a tool that is gone", Tools: []string{"no_such_tool"}, ResolvedModel: "scripted"}
	if _, err := first.Recorder().Annotate(ctx, daxa2a.PeerNS, gone); err != nil {
		first.Close()
		t.Fatal(err)
	}
	mainID := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	model := &peerScript{calls: [][2]string{
		{daxa2a.SendTool, `{"peer":"p3","input":"one"}`},
		{daxa2a.ListTool, `{}`},
		{daxa2a.SendTool, `{"peer":"gone","input":"two"}`},
		{daxa2a.ListTool, `{}`},
	}}
	resumed, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), mainID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	end, err := driven(t, ctx, resumed, agent.Rules{}, openresponses.UserText("go on"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the resumed session's run: %+v, %v", end, err)
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("output %d: %s", i, o)
	}
	if len(out) != 4 {
		t.Fatalf("outputs %q", out)
	}
	if !strings.Contains(out[0], "peer saw 1 user messages: [one]") {
		t.Errorf("the send to p3 = %q, want its answer", out[0])
	}
	if !strings.Contains(out[1], "6 peers") || !strings.Contains(out[1], "conversation main: idle") {
		t.Errorf("peers = %q, want 6 peers and p3's conversation", out[1])
	}
	if n := strings.Count(out[1], "not built in this process"); n != 5 {
		t.Errorf("peers lists %d peers as not built, want the 5 others", n)
	}
	if !strings.Contains(out[2], "could not be built again from its definition on the record") {
		t.Errorf("the send to gone = %q, want it lost", out[2])
	}
	if !strings.Contains(out[3], "gone: not available: the peer gone could not be built again") || strings.Count(out[3], "not built in this process") != 4 {
		t.Errorf("peers after = %q, want gone lost and 4 others not built", out[3])
	}
}
