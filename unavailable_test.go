package dax

import (
	"testing"

	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	wslanguage "github.com/ChristopherDavenport/workspace-mcp/language"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// A set the session was set up to use and the workspace does not serve is one line,
// once; a set nobody configured is none; what is served is none.
func TestSetsConfiguredButNotServedAreUnavailable(t *testing.T) {
	served := func(ids ...string) func(string) bool {
		return func(id string) bool {
			for _, s := range ids {
				if s == id {
					return true
				}
			}
			return false
		}
	}
	all := []string{wsbox.PeerSetID, wsbox.PeerPlaceSetID, wsbox.CheckSetID, wsbox.ServiceSetID, wslanguage.ID}
	configured := &boxconfig.Resolved{Checks: map[string]boxconfig.Check{"test": {}}, Services: &boxconfig.Services{}}
	for _, tc := range []struct {
		name     string
		serves   func(string) bool
		language bool
		resolved *boxconfig.Resolved
		want     []string // names
	}{
		{"nothing configured, nothing served", served(), false, &boxconfig.Resolved{}, []string{"peers' own places"}},
		{"everything configured and served", served(all...), true, configured, nil},
		{"configured, none served", served(), true, configured, []string{"language servers", "checks", "services", "peers' own places"}},
		{"only the check set missing", served(wsbox.PeerSetID, wsbox.PeerPlaceSetID, wsbox.ServiceSetID, wslanguage.ID), true, configured, []string{"checks"}},
		{"unconfigured sets are no line", served(wsbox.PeerSetID, wsbox.PeerPlaceSetID), false, &boxconfig.Resolved{}, nil},
		{"language asked outside a box", served(), true, nil, []string{"language servers"}},
		{"outside a box, nothing asked", served(), false, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, u := range unavailableSets(tc.serves, tc.language, tc.resolved) {
				got = append(got, u.Name)
				if u.Reason == "" {
					t.Errorf("%s has no reason", u.Name)
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("lines %q, want %q", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("lines %q, want %q", got, tc.want)
				}
			}
		})
	}
}
