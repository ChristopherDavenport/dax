package extension

import "context"

// The types below are box_fetch's, the session's process box fetching
// packages on the box host (dax-box builds the tool from them). They are
// plain values of this package, never the box host's own types, so an
// extension and a program built on dax need no import of dax's internals
// to fetch: the session's Env gives the BoxFetcher, and a program's Env
// gives the same.

// BoxFetch is a box_fetch call: the ecosystem whose packages are fetched
// (the box host's name for it, such as go or npm), the directory in the
// box whose project needs them (absolute), and the packages to add, as the
// package manager spells them. Add is empty to resolve manifests the
// person or the model edited by hand.
type BoxFetch struct {
	Ecosystem, Dir string
	Add            []string
}

// BoxFetchPrepared is a prepared fetch, which the person is asked about
// before anything runs. ID names it to RunFetch or DropFetch. Question is
// the text to show the person: what runs, the hosts it reaches, and each
// manifest's changes from HEAD. Repo and Dir say where in the clone the
// fetch works, Commands are the commands it would run, and Hosts are the
// registries its download may reach.
type BoxFetchPrepared struct {
	ID, Question, Ecosystem, Repo, Dir string
	Add                                []string
	Commands                           [][]string
	Hosts                              []string
}

// BoxFetchedFile is one path a fetch brought back into the box's clone,
// and how: "whole", "fields <members>" or "new".
type BoxFetchedFile struct {
	Path, How string
}

// BoxFetchOutcome is what a run of a prepared fetch did. Ran counts the
// commands that exited 0; Failed names the first that did not, with Exit
// its status, and then nothing came back. Output is the download's last
// output. Brought are the manifests written back into the clone, and
// Copied, Kept and Replaced count what the caches were filled with.
type BoxFetchOutcome struct {
	Ran      int
	Failed   string
	Exit     int
	Output   string
	Brought  []BoxFetchedFile
	Copied   int
	Kept     int
	Replaced int
}

// BoxFetcher fetches packages for the session's box on the box host. It
// is exported because box_fetch is an extension's tool and an extension
// reaches the box only through the session's Env: the fetch has three
// steps, prepare (which shows the person the question), run once the
// person says yes, and drop when they do not or nothing ran, so each is a
// method. Nil from Env.BoxFetcher means the session is not in a process
// box made for its run, and there is nothing to fetch for.
type BoxFetcher interface {
	// PrepareFetch copies the manifests of f and diffs them, and returns
	// the fetch waiting for RunFetch or DropFetch under its ID.
	PrepareFetch(ctx context.Context, f BoxFetch) (BoxFetchPrepared, error)
	// RunFetch runs the prepared fetch id once, and returns its outcome,
	// which a failed command is part of rather than an error.
	RunFetch(ctx context.Context, id string) (BoxFetchOutcome, error)
	// DropFetch removes the prepared fetch id without running it. A fetch
	// that is already gone is no error.
	DropFetch(ctx context.Context, id string) error
}
