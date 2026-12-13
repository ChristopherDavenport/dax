package agent

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/box"
)

// A resumed session's box host is asked to start from what the session's
// finishes brought back: the last branch for each repository, whatever
// else the entries say.
func TestBoxBroughtBackReadsTheLastBranchOfEachRepository(t *testing.T) {
	ctx := context.Background()
	o := options(t, &scripted{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "hello", nil); err != nil {
		t.Fatal(err)
	}
	for _, r := range []box.Result{
		{Box: "dax-p-1-aaaaaaaa", Brought: []box.Brought{{Repo: "/src/a", Branch: "dax/aaaaaaaa/main", Commits: 1}, {Repo: "/src/b", Branch: "dax/aaaaaaaa/feature", Commits: 2}}},
		{Box: "dax-p-1-bbbbbbbb", Branches: []string{"no structured part"}},
		{Box: "dax-p-1-cccccccc", Brought: []box.Brought{{Repo: "/src/a", Branch: "dax/aaaaaaaa/main-2", Commits: 3}}},
	} {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		s.RecordBox(ctx, raw)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := BoxBroughtBack(ctx, o.Root, id)
	if err != nil {
		t.Fatal(err)
	}
	want := []box.Brought{{Repo: "/src/a", Branch: "dax/aaaaaaaa/main-2", Commits: 3}, {Repo: "/src/b", Branch: "dax/aaaaaaaa/feature", Commits: 2}}
	if !slices.Equal(got, want) {
		t.Errorf("brought back %+v, want %+v", got, want)
	}
}

// No store, no id, or a session with no box entry asks for nothing.
func TestBoxBroughtBackWithNothingRecorded(t *testing.T) {
	ctx := context.Background()
	if got, err := BoxBroughtBack(ctx, t.TempDir(), "01a26d85-1d6a-77a0-a61c-c2d8a6a6535b"); err != nil || got != nil {
		t.Errorf("an empty directory gave %v, %v; want nothing", got, err)
	}
	if got, err := BoxBroughtBack(ctx, "", ""); err != nil || got != nil {
		t.Errorf("no store gave %v, %v; want nothing", got, err)
	}
	o := options(t, &scripted{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "hello", nil); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := BoxBroughtBack(ctx, o.Root, id); err != nil || len(got) != 0 {
		t.Errorf("a session with no box entry gave %v, %v; want nothing", got, err)
	}
}
