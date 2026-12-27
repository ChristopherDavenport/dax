package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// #164: Reopen with an ID resumes that session over the live settings,
// on the model its record last ran; this session's own ID is refused.
func TestReopenResumesAnotherSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	a, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, a, "the auth refactor", nil); err != nil {
		t.Fatal(err)
	}
	first := a.ID()
	b, err := a.Reopen(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	if _, err := b.Reopen(ctx, b.ID()); err == nil {
		t.Error("resuming the session itself should be refused")
	}
	if err := b.SetModel("other"); err != nil {
		t.Fatal(err)
	}
	c, err := b.Reopen(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	defer c.Close()
	if c.ID() != first {
		t.Fatalf("resumed %q, want %q", c.ID(), first)
	}
	// The resumed session goes on with the model its record last ran,
	// not the one /model set in the session it was reopened from.
	if c.Model() != "echo" {
		t.Errorf("model %q after resume, want the recorded echo", c.Model())
	}
	if _, err := promptOn(ctx, c, "go on", nil); err != nil {
		t.Fatal(err)
	}
	items := openresponses.Items(c.ag.State().Transcript)
	if len(items) < 3 || !strings.Contains(itemsText(items), "the auth refactor") {
		t.Errorf("resumed transcript %q, want the earlier conversation's head", itemsText(items))
	}
}

// #164: /name writes an info entry the session's name reads back and
// this project's listing shows; a name is one line, not empty.
func TestASessionsNameIsListed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, bad := range []string{"", "  ", "two\nlines", "bell\a", strings.Repeat("x", 201)} {
		if err := s.SetName(ctx, bad); err == nil {
			t.Errorf("SetName(%q) should be refused", bad)
		}
	}
	if err := s.SetName(ctx, "auth refactor"); err != nil {
		t.Fatal(err)
	}
	if s.Name() != "auth refactor" || s.Info().Name != "auth refactor" {
		t.Errorf("name %q, info %q", s.Name(), s.Info().Name)
	}
	// Elsewhere in the store: a session in another project.
	other := options(t, &echo.Adapter{})
	other.Root = o.Root
	x, err := New(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	x.Close()
	sums, err := s.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 1 || sums[0].Header.ID != s.ID() || sums[0].Name != "auth refactor" {
		t.Errorf("sessions %+v, want this one alone, named", sums)
	}
	listed, err := List(ctx, o.Root, o.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Name != "auth refactor" {
		t.Errorf("dax sessions list's sessions %+v, want the name", listed)
	}
}

// An A2A caller's conversation is in the store, marked as the caller's,
// and /resume neither lists nor continues it: its text is not the
// person's (#164).
func TestResumeLeavesOutACallersConversation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.OpenPeer(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	sums, err := s.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sum := range sums {
		if sum.Header.ID == p.ID() {
			t.Errorf("/resume lists the caller's conversation %s", p.ID())
		}
	}
	if len(sums) != 1 || sums[0].Header.ID != s.ID() {
		t.Errorf("sessions %d, want this one alone", len(sums))
	}
	listed, err := List(ctx, o.Root, o.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var marked bool
	for _, sum := range listed {
		marked = marked || sum.Header.ID == p.ID() && sessionOrigin(sum.Header) == originPeer
	}
	if !marked {
		t.Errorf("the caller's conversation is not in the store marked as one: %d listed", len(listed))
	}
}
