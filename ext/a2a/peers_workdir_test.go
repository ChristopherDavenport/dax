//go:build oldroute

package a2a_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// A created peer's working directory is in its definition on the record, and a
// session resumed from the record builds the peer again working from it.
func TestAPeersWorkdirIsFoundAgainOnAResume(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	create := [2]string{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","instructions":"You are the ` + peerMarker + ` reviewer.","tools":["read"],"workdir":"sub/deep"}`}
	one := [2]string{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`}
	two := [2]string{daxa2a.SendTool, `{"peer":"reviewer","input":"two"}`}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	first, err := agent.New(t.Context(), peerOptions(&peerScript{calls: [][2]string{create, one}}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	end, err := driven(t, ctx, first, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		first.Close()
		t.Fatalf("the first session's run: %+v, %v", end, err)
	}
	mainID := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	model := &peerScript{calls: [][2]string{create, one, two}}
	resumed, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), mainID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	if end, err = driven(t, ctx, resumed, agent.Rules{}, openresponses.UserText("go on")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the resumed session's run: %+v, %v", end, err)
	}
	model.mu.Lock()
	instr := slices.Clone(model.peerInstr)
	model.mu.Unlock()
	if len(instr) != 1 || !strings.Contains(instr[0], "Your working directory is sub/deep, inside the shared workspace") {
		t.Errorf("the resumed peer's instructions = %q, want its working directory named", instr)
	}
	main, err := store.Open(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range main.Path(main.Leaf()) {
		if ce, ok := e.(*agentsession.CustomEntry); ok && ce.NS == daxa2a.PeerNS {
			b, _ := agentsession.MarshalEntry(ce)
			found = found || strings.Contains(string(b), `workdir`) && strings.Contains(string(b), `sub/deep`)
		}
	}
	if !found {
		t.Error("the peer's definition on the record does not hold its working directory")
	}
}
