package agent

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/openresponses/echo"
)

func TestCoAuthorLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, model, want string }{
		{"dax", "claude-opus-5-5", "When you write a git commit message, end it with a blank line and then this trailer line exactly: " +
			"Co-Authored-By: Dax claude-opus-5-5 <noreply+dax@christopherdavenport.tech>"},
		{"ébène", "m", "When you write a git commit message, end it with a blank line and then this trailer line exactly: " +
			"Co-Authored-By: Ébène m <noreply+dax@christopherdavenport.tech>"},
		{"dax", "", "When you write a git commit message, end it with a blank line and then this trailer line exactly: " +
			"Co-Authored-By: Dax <noreply+dax@christopherdavenport.tech>"},
	} {
		if got := coAuthorLine(c.name, c.model); got != c.want {
			t.Errorf("coAuthorLine(%q, %q) = %q, want %q", c.name, c.model, got, c.want)
		}
	}
}

// co_author adds a part of dax's own naming the session's model, which
// follows /model at the next render; without it there is no part.
func TestCoAuthorPartNamesTheSessionsModel(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		ctx := context.Background()
		o := options(t, &echo.Adapter{})
		o.Model = "first-model"
		o.CoAuthor = on
		s, err := New(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		part := func() string {
			for _, p := range s.Kit.Parts() {
				if p.ID == PartCoAuthor {
					if p.Source != "dax" {
						t.Errorf("source = %q", p.Source)
					}
					return p.Text
				}
			}
			return ""
		}
		want := ""
		if on {
			want = coAuthorLine("dax", "first-model")
		}
		if got := part(); got != want {
			t.Fatalf("co-author %v: part = %q, want %q", on, got, want)
		}
		if !on {
			continue
		}
		if err := s.SetModel("second-model"); err != nil {
			t.Fatal(err)
		}
		if _, err := promptOn(ctx, s, "hi", nil); err != nil {
			t.Fatal(err)
		}
		if got, want := part(), coAuthorLine("dax", "second-model"); got != want {
			t.Errorf("after /model: part = %q, want %q", got, want)
		}
	}
}
