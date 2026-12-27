package a2a_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// A created peer's working directory is in its definition on the record, and a
// session resumed from the record builds the peer again working from it.
func TestAPeersWorkdirIsFoundAgainOnAResume(t *testing.T) {
	t.Parallel()
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	model := script(map[string][][2]string{"main": {made("reviewer", "R", `,"tools":["read"],"workdir":"sub/deep"`), sendAgent("reviewer", "one")}})
	o, _ := rolesOptions(model, store, dir, userDir)
	first, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	answered(t, first, agent.Rules{})
	const where = "Your working directory is sub/deep, inside the shared workspace"
	if got := model.of("R").instructions; !strings.Contains(got, where) {
		t.Errorf("the peer's instructions = %q, want its working directory named", got)
	}
	mainID := first.ID()
	model = script(map[string][][2]string{"main": {sendAgent("reviewer", "two")}})
	resumed := reopened(t, first, o, model)
	answered(t, resumed, agent.Rules{})
	if got := model.of("R").instructions; !strings.Contains(got, where) {
		t.Errorf("the resumed peer's instructions = %q, want its working directory named", got)
	}
	main, err := store.Open(t.Context(), mainID)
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
