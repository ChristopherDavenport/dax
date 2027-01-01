package policy

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
)

// A pass's set ranks as the extensions do, so it holds a copy of every ask
// that ranking would shadow and the passes do not answer: the project's and
// the extensions', not the user's, which outranks it.
func TestAPassSetRepeatsTheAsksItWouldShadow(t *testing.T) {
	t.Parallel()
	p, err := Build(Settings{
		Shipped: []Shipped{
			{Name: "coding", Owns: []string{"read"}, Rules: Rules{Ask: []string{"read(named)", "read(other)"}}},
			{Name: "peeker", Owns: []string{"read"}, Rules: Rules{Ask: []string{"read"}}},
		},
		User:    Rules{Ask: []string{"read(users)"}},
		Project: Rules{Ask: []string{"read(projects)", "read(!carved)"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	allow := []agentpolicy.Rule{{Tool: "read", Spec: "pass:x"}}
	set := PassSet(p, allow, func(r agentpolicy.Rule) bool {
		return r.Source.Name == SourceExtension("coding") && r.Spec == "named"
	})
	if set.Source.Name != SourcePass || set.Source.Rank != rankExtension || !set.Source.Trusted {
		t.Errorf("source %+v", set.Source)
	}
	var asks []string
	for _, r := range set.Ask {
		asks = append(asks, r.Source.Name+" "+r.Spec)
	}
	slices.Sort(asks)
	want := []string{"extension:coding other", "extension:peeker ", SourceProject + " projects"}
	slices.Sort(want)
	if !slices.Equal(asks, want) {
		t.Errorf("asks %q, want %q", asks, want)
	}
	if len(set.Allow) != 1 || len(set.Deny) != 0 {
		t.Errorf("allow %v, deny %v", set.Allow, set.Deny)
	}
}
