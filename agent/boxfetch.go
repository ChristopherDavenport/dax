package agent

import (
	"context"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/box"
)

// fetchHost is what a box_fetch call needs of the session's executor: the
// three fetch requests *Executor makes to the box host. It is an interface
// so the mapping below is tested without a box host.
type fetchHost interface {
	FetchPrepare(ctx context.Context, req box.FetchRequest) (box.FetchPrepared, error)
	FetchRun(ctx context.Context, id string) (box.FetchOutcome, error)
	FetchDrop(ctx context.Context, id string) error
}

// boxFetcher is the session's extension.BoxFetcher: each call maps the
// extension's plain types to the box host's and back.
type boxFetcher struct{ h fetchHost }

var _ extension.BoxFetcher = boxFetcher{}

// PrepareFetch implements extension.BoxFetcher.
func (b boxFetcher) PrepareFetch(ctx context.Context, f extension.BoxFetch) (extension.BoxFetchPrepared, error) {
	p, err := b.h.FetchPrepare(ctx, box.FetchRequest{Ecosystem: f.Ecosystem, Dir: f.Dir, Add: f.Add})
	if err != nil {
		return extension.BoxFetchPrepared{}, err
	}
	return extension.BoxFetchPrepared{
		ID:        p.ID,
		Question:  p.Text,
		Ecosystem: p.Ecosystem,
		Repo:      p.Repo,
		Dir:       p.Dir,
		Add:       p.Add,
		Commands:  p.Commands,
		Hosts:     p.Hosts,
	}, nil
}

// RunFetch implements extension.BoxFetcher.
func (b boxFetcher) RunFetch(ctx context.Context, id string) (extension.BoxFetchOutcome, error) {
	o, err := b.h.FetchRun(ctx, id)
	if err != nil {
		return extension.BoxFetchOutcome{}, err
	}
	out := extension.BoxFetchOutcome{
		Ran:      o.Run.Ran,
		Failed:   o.Run.Failed,
		Exit:     o.Run.Exit,
		Output:   o.Output,
		Copied:   o.Ingest.Copied,
		Kept:     o.Ingest.Kept,
		Replaced: o.Ingest.Replaced,
	}
	for _, f := range o.Brought {
		out.Brought = append(out.Brought, extension.BoxFetchedFile{Path: f.Path, How: f.How})
	}
	return out, nil
}

// DropFetch implements extension.BoxFetcher.
func (b boxFetcher) DropFetch(ctx context.Context, id string) error {
	return b.h.FetchDrop(ctx, id)
}

// boxFetcherOf is the BoxFetcher of the session's executor x: nil when
// there is none, or when it cannot reach a process box made for this run
// (CanFetch), so the session offers no fetch.
func boxFetcherOf(x *Executor) extension.BoxFetcher {
	if x == nil || !x.CanFetch() {
		return nil
	}
	return boxFetcher{h: x}
}
