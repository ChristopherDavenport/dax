package a2a_test

// agents stays short with many made agents.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// agents lists the made agents this process has built with what each is at, one at
// work with the context it works in, then the latest made of those it has not
// built, at most 20 in full, and names the rest.
func TestAgentsStaysShortWithManyMade(t *testing.T) {
	t.Parallel()
	store, dir, userDir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
	first, err := agent.New(t.Context(), peerOptions(&told{}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	beginMain(t, first, daxa2a.AgentsTool, `{}`)
	for i := range 32 {
		def := daxa2a.Definition{Name: fmt.Sprintf("p%02d", i), Description: "works", Instructions: "You are ROLE-P.", ResolvedModel: "scripted"}
		if _, err := first.Recorder().Annotate(context.Background(), daxa2a.PeerNS, def); err != nil {
			t.Fatal(err)
		}
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	model := &told{hold: make(chan struct{})}
	s, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	_, idle := tellMain(t, s, daxa2a.AgentSendTool, agentCall("p05", "a", ""))
	busy := beginMain(t, s, daxa2a.AgentSendTool, agentCall("p02", "wait b", ""))
	list := beginMain(t, s, daxa2a.AgentsTool, `{}`)
	for _, want := range []string{
		"p02: working; its contexts " + contextOf(t, busy) + " (working)\n",
		"p05: idle; its contexts " + contextOf(t, idle) + "\n",
	} {
		if !strings.Contains(list, want) {
			t.Errorf("agents lacks %q: %s", want, list)
		}
	}
	var names []string
	for line := range strings.SplitSeq(list, "\n") {
		if name, ok := strings.CutSuffix(line, ": created, in this session"); ok {
			names = append(names, name)
		}
	}
	// The latest made first, 20 of them; the 10 before are named.
	var want []string
	for i := 31; len(want) < 20; i-- {
		want = append(want, fmt.Sprintf("p%02d", i))
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("listed %v, want %v", names, want)
	}
	if !strings.Contains(list, "10 more, created before those and not built in this process: ") || !strings.Contains(list, "p11") {
		t.Errorf("agents lacks the line that names the rest: %s", list)
	}
	close(model.hold)
	rest(t, s)
}
