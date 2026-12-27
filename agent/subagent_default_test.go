package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses/echo"
)

// /model subagent changes the sub-agent default: with none there are no
// side units and it is refused; a role is refused; with a catalogue an
// entry's name is taken and recorded as the name.
func TestTheSubagentDefaultIsSetByEntryOrIDAndNeverByRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		sub     string
		models  []ModelEntry
		set     string
		refused string
	}{
		{name: "no default", set: "flash", refused: "no side units"},
		{name: "a catalogue with no default", models: []ModelEntry{{Name: "deep", Model: "pro", Use: "hard work"}}, set: "deep", refused: "no side units"},
		{name: "a role", sub: "flash", set: "main", refused: "no roles"},
		{name: "a role beside a catalogue", models: []ModelEntry{{Name: "deep", Model: "pro", Use: "hard work", Default: true}}, set: "subagent", refused: "entries deep"},
		{name: "an id", sub: "flash", set: "pro"},
		{name: "an entry", models: []ModelEntry{{Name: "deep", Model: "pro", Use: "hard work", Default: true}, {Name: "quick", Model: "flash", Use: "lookups"}}, set: "quick"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t, &echo.Adapter{})
			o.SubagentModel, o.Models = tc.sub, tc.models
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			err = s.SetSubagentModel(tc.set)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("SetSubagentModel(%q): %v, want an error saying %q", tc.set, err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := s.SubagentModel(); got != tc.set {
				t.Errorf("sub-agent model %q, want %q", got, tc.set)
			}
			if got := recordedSubagentModel(s.Kit.Session(), s.Kit.Session().Leaf()); got != tc.set {
				t.Errorf("recorded %q, want %q", got, tc.set)
			}
		})
	}
}
