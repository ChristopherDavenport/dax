package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentmemory/filestore"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// A memory entry another session writes between two turns re-renders
// the instructions under each_call, re-writing the cached prefix; under
// the held modes the second request carries the first's instructions
// byte for byte, and the write reaches the model as one note message.
func TestInstructionsHoldWhileTheCacheIsWarm(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		refresh agentkit.Refresh
		held    bool
	}{
		{"when_cold", agentkit.RefreshWhenCold(time.Hour), true},
		{"never", agentkit.RefreshNever(), true},
		{"each_call", agentkit.RefreshEachCall(), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			w := &wire{next: &echo.Adapter{}}
			o := options(t, w)
			o.InstructionRefresh = c.refresh
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := promptOn(ctx, s, "hello", nil); err != nil {
				t.Fatal(err)
			}
			mem, err := filestore.Open(filepath.Join(o.UserDir, "memory"))
			if err != nil {
				t.Fatal(err)
			}
			const fact = "The build uses tabs."
			if _, err := mem.Put(ctx, agentmemory.Entry{Scope: "user", Name: "tabs", Content: fact}); err != nil {
				t.Fatal(err)
			}
			if _, err := promptOn(ctx, s, "again", nil); err != nil {
				t.Fatal(err)
			}
			// The echo model calls a tool and then answers: two
			// requests a turn, the second turn's from index 2.
			if len(w.reqs) != 4 {
				t.Fatalf("%d requests, want 4", len(w.reqs))
			}
			first, second := w.reqs[0], w.reqs[3]
			for i, r := range w.reqs[1:] {
				if held := r.Instructions == first.Instructions; held != (c.held || i == 0) {
					t.Fatalf("request %d: instructions held = %v, want %v", i+1, held, c.held || i == 0)
				}
			}
			if got := strings.Contains(second.Instructions, fact); got == c.held {
				t.Errorf("second instructions hold the new entry = %v, want %v", got, !c.held)
			}
			notes := 0
			for _, it := range sentInput(second) {
				if m, ok := it.(*openresponses.Message); ok && strings.Contains(m.Text(), fact) {
					notes++
				}
			}
			if want := map[bool]int{true: 1, false: 0}[c.held]; notes != want {
				t.Errorf("%d note messages give the new entry, want %d", notes, want)
			}
		})
	}
}
