package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses/echo"
)

// A resume writes no copy of the session's env entry: the entry a
// session records carries its place statement in the canonical form
// the store hands back, so the entry a resume compares with the one
// recorded is the same bytes (agentsession's env entry compares its
// place as written).
func TestAResumeWritesNoCopyOfTheEnvEntry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "hi", nil); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r, err := Resume(ctx, o, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := promptOn(ctx, r, "again", nil); err != nil {
			t.Fatal(err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
	}
	path, err := Project(ctx, o.Root, id, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var envs int
	for _, line := range strings.Split(string(data), "\n") {
		var e struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.Type == "env" {
			envs++
		}
	}
	if envs != 1 {
		t.Errorf("the session has %d env entries after two resumes, want 1", envs)
	}
}
