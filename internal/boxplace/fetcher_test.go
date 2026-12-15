package boxplace

import (
	"context"
	"slices"
	"strings"
	"testing"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/extension"
)

// fetchPlace is a place whose statement records the fetch hosts; the planning
// path reads no maker, so there is none.
func fetchPlace(hosts map[string][]string) *Place {
	return &Place{made: agentworkspace.Made{ID: "p1", FetchHosts: hosts}}
}

// PlanFetch checks a fetch with the maker's rules and says the hosts the
// place records for its ecosystem; an ecosystem the place has no fetch for is
// refused and named with those it has. Nothing is run.
func TestFetcherPlanFetch(t *testing.T) {
	hosts := map[string][]string{
		"npm": {"registry.npmjs.org"},
		"go":  {"proxy.golang.org", "sum.golang.org"},
	}
	for _, tc := range []struct {
		name     string
		hosts    map[string][]string
		fetch    extension.BoxFetch
		wantErr  string
		wantHost []string
	}{
		{
			name:     "a recorded ecosystem's hosts are the plan's",
			hosts:    hosts,
			fetch:    extension.BoxFetch{Ecosystem: "go", Dir: "app", Add: []string{"golang.org/x/sync@v0.25.0"}},
			wantHost: []string{"proxy.golang.org", "sum.golang.org"},
		},
		{
			name:     "the project itself, with no packages, is a plan",
			hosts:    hosts,
			fetch:    extension.BoxFetch{Ecosystem: "npm", Dir: "."},
			wantHost: []string{"registry.npmjs.org"},
		},
		{
			name:    "an ecosystem the place has no fetch for names those it has",
			hosts:   hosts,
			fetch:   extension.BoxFetch{Ecosystem: "cargo"},
			wantErr: `ecosystem "cargo" has no fetch in this place; it has: go, npm`,
		},
		{
			name:    "a place with no fetch at all says none",
			hosts:   nil,
			fetch:   extension.BoxFetch{Ecosystem: "go"},
			wantErr: `ecosystem "go" has no fetch in this place; it has: none`,
		},
		{
			name:    "a directory outside the project is the maker's refusal",
			hosts:   hosts,
			fetch:   extension.BoxFetch{Ecosystem: "go", Dir: "/etc"},
			wantErr: "is not local to the location",
		},
		{
			name:    "a directory that is not clean is the maker's refusal",
			hosts:   hosts,
			fetch:   extension.BoxFetch{Ecosystem: "go", Dir: "web/../web"},
			wantErr: "is not clean",
		},
		{
			name:    "no ecosystem is the maker's refusal",
			hosts:   hosts,
			fetch:   extension.BoxFetch{Dir: "app"},
			wantErr: "names no ecosystem",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f extension.BoxFetcher = fetchPlace(tc.hosts).Fetcher()
			plan, err := planOf(f, tc.fetch)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("PlanFetch error %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("PlanFetch: %v", err)
			}
			if plan.Ecosystem != tc.fetch.Ecosystem || plan.Dir != tc.fetch.Dir || !slices.Equal(plan.Add, tc.fetch.Add) {
				t.Errorf("the plan is %+v, want the fetch %+v", plan, tc.fetch)
			}
			if !slices.Equal(plan.Hosts, tc.wantHost) {
				t.Errorf("the plan's hosts are %v, want %v", plan.Hosts, tc.wantHost)
			}
		})
	}
}

// planOf is f's plan for b, for the table.
func planOf(f extension.BoxFetcher, b extension.BoxFetch) (extension.BoxFetchPlan, error) {
	return f.PlanFetch(context.Background(), b)
}

// The plan's hosts are the place's own copy: changing the plan does not
// change what the place records.
func TestFetcherPlanHostsAreACopy(t *testing.T) {
	recorded := map[string][]string{"go": {"proxy.golang.org"}}
	plan, err := planOf(fetchPlace(recorded).Fetcher(), extension.BoxFetch{Ecosystem: "go"})
	if err != nil {
		t.Fatal(err)
	}
	plan.Hosts[0] = "evil.example"
	if recorded["go"][0] != "proxy.golang.org" {
		t.Errorf("the place's hosts became %v after the plan changed", recorded["go"])
	}
}
