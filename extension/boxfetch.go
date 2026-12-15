package extension

import (
	"context"

	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// The types below are box_fetch's: a fetch of an ecosystem's packages into
// the session's box place, run by the place maker (dax-box builds the tool
// from them). They are plain values of this package, never the maker's own
// request types, so an extension and a program built on dax need no import
// of dax's internals to fetch: the session's Env gives the BoxFetcher, and a
// program's Env gives the same.

// BoxFetch is a fetch the model asks for: an ecosystem's dependencies, in a
// directory of the project, with packages to add. Ecosystem is the place's
// name for it (such as go or npm), Dir is relative to the project (""
// and "." are the project itself), and Add lists the packages as the
// ecosystem's package manager spells them, empty to resolve manifests
// edited by hand.
type BoxFetch struct {
	Ecosystem, Dir string
	Add            []string
}

// BoxFetchPlan is what a fetch would do, said to the person before it runs.
// Nothing is run or kept for it. Hosts are the hosts the fetch's download
// may reach.
type BoxFetchPlan struct {
	Ecosystem, Dir string
	Add            []string
	Hosts          []string
}

// BoxFetcher fetches into the session's box place. Env.BoxFetcher is nil when
// the session has no such place.
//
// Interim: a box workspace will offer fetch among its own tools, and this goes then.
type BoxFetcher interface {
	// PlanFetch checks f against the place and says what it would reach; it runs nothing.
	PlanFetch(ctx context.Context, f BoxFetch) (BoxFetchPlan, error)
	// Fetch runs f and brings its files and caches into the place.
	Fetch(ctx context.Context, f BoxFetch) (workspace.FetchResult, error)
}
