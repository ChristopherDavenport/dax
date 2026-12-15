package boxplace

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/extension"
)

// Fetcher is the place's fetch as box_fetch runs it: PlanFetch checks a fetch
// against the place's ecosystems and says what it would reach, and Fetch runs
// it in the place (Place.Fetch), which brings the files and caches back.
func (p *Place) Fetcher() extension.BoxFetcher { return fetcher{p: p} }

// fetcher is the place's extension.BoxFetcher.
type fetcher struct{ p *Place }

// PlanFetch checks f with the maker's own rules, then finds the ecosystem's
// fetch hosts the place's statement records. An ecosystem the place has no
// fetch for is an error that names those it has. It runs nothing.
func (f fetcher) PlanFetch(_ context.Context, b extension.BoxFetch) (extension.BoxFetchPlan, error) {
	req := workspace.FetchRequest{Ecosystem: b.Ecosystem, Dir: b.Dir, Add: b.Add}
	if err := req.Check(); err != nil {
		return extension.BoxFetchPlan{}, err
	}
	hosts, ok := f.p.made.FetchHosts[b.Ecosystem]
	if !ok {
		return extension.BoxFetchPlan{}, fmt.Errorf("ecosystem %q has no fetch in this place; it has: %s", b.Ecosystem, fetchNames(f.p.made.FetchHosts))
	}
	return extension.BoxFetchPlan{Ecosystem: b.Ecosystem, Dir: b.Dir, Add: slices.Clone(b.Add), Hosts: slices.Clone(hosts)}, nil
}

// Fetch runs b in the place through the maker, as Place.Fetch does.
func (f fetcher) Fetch(ctx context.Context, b extension.BoxFetch) (workspace.FetchResult, error) {
	return f.p.Fetch(ctx, workspace.FetchRequest{Ecosystem: b.Ecosystem, Dir: b.Dir, Add: b.Add})
}

// fetchNames are the ecosystems a place has a fetch for, sorted and joined,
// or "none" when it has none.
func fetchNames(hosts map[string][]string) string {
	if len(hosts) == 0 {
		return "none"
	}
	return strings.Join(slices.Sorted(maps.Keys(hosts)), ", ")
}
