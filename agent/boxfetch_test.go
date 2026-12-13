package agent

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/box"
)

// stubHost is a fetchHost that answers what it is given and records the
// request it got, so the mapping is checked both ways.
type stubHost struct {
	req      box.FetchRequest
	prepared box.FetchPrepared
	prepErr  error
	gotID    string
	outcome  box.FetchOutcome
	runErr   error
	dropErr  error
}

func (s *stubHost) FetchPrepare(_ context.Context, req box.FetchRequest) (box.FetchPrepared, error) {
	s.req = req
	return s.prepared, s.prepErr
}

func (s *stubHost) FetchRun(_ context.Context, id string) (box.FetchOutcome, error) {
	s.gotID = id
	return s.outcome, s.runErr
}

func (s *stubHost) FetchDrop(_ context.Context, id string) error {
	s.gotID = id
	return s.dropErr
}

// A prepare maps the extension's request to the box host's and the
// prepared fetch back, with the question as the text the box host wrote.
func TestBoxFetcherPrepareMapsBothWays(t *testing.T) {
	for _, tc := range []struct {
		name    string
		in      extension.BoxFetch
		host    stubHost
		want    extension.BoxFetchPrepared
		wantReq box.FetchRequest
		err     bool
	}{
		{
			name:    "a fetch with packages",
			in:      extension.BoxFetch{Ecosystem: "go", Dir: "/work/app", Add: []string{"golang.org/x/sync@v0.25.0"}},
			host:    stubHost{prepared: box.FetchPrepared{ID: "0123456789abcdef", Ecosystem: "go", Repo: "/work", Dir: "app", Add: []string{"golang.org/x/sync@v0.25.0"}, Commands: [][]string{{"go", "get"}}, Hosts: []string{"proxy.golang.org"}, Text: "Fetch go packages?"}},
			want:    extension.BoxFetchPrepared{ID: "0123456789abcdef", Question: "Fetch go packages?", Ecosystem: "go", Repo: "/work", Dir: "app", Add: []string{"golang.org/x/sync@v0.25.0"}, Commands: [][]string{{"go", "get"}}, Hosts: []string{"proxy.golang.org"}},
			wantReq: box.FetchRequest{Ecosystem: "go", Dir: "/work/app", Add: []string{"golang.org/x/sync@v0.25.0"}},
		},
		{
			name:    "a fetch that resolves hand-edited manifests",
			in:      extension.BoxFetch{Ecosystem: "npm", Dir: "/work"},
			host:    stubHost{prepared: box.FetchPrepared{ID: "fedcba9876543210", Ecosystem: "npm", Repo: "/work", Dir: ".", Text: "Fetch npm packages?"}},
			want:    extension.BoxFetchPrepared{ID: "fedcba9876543210", Question: "Fetch npm packages?", Ecosystem: "npm", Repo: "/work", Dir: "."},
			wantReq: box.FetchRequest{Ecosystem: "npm", Dir: "/work"},
		},
		{
			name:    "a refused prepare is an error",
			in:      extension.BoxFetch{Ecosystem: "go", Dir: "/elsewhere"},
			host:    stubHost{prepErr: errors.New("dir /elsewhere is in no repository the box cloned")},
			wantReq: box.FetchRequest{Ecosystem: "go", Dir: "/elsewhere"},
			err:     true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := boxFetcher{h: &tc.host}
			got, err := b.PrepareFetch(context.Background(), tc.in)
			if (err != nil) != tc.err {
				t.Fatalf("PrepareFetch error %v, want an error %t", err, tc.err)
			}
			if !reflect.DeepEqual(tc.host.req, tc.wantReq) {
				t.Errorf("the box host got %+v, want %+v", tc.host.req, tc.wantReq)
			}
			if !tc.err && !reflect.DeepEqual(got, tc.want) {
				t.Errorf("PrepareFetch = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A run maps the box host's outcome to the extension's: the download's
// result, its output, what came back and the ingest's counts.
func TestBoxFetcherRunMapsTheOutcome(t *testing.T) {
	for _, tc := range []struct {
		name string
		host stubHost
		want extension.BoxFetchOutcome
		err  bool
	}{
		{
			name: "a run that brought files back",
			host: stubHost{outcome: box.FetchOutcome{
				Run:     box.FetchRunResult{Ran: 2},
				Output:  "go: downloading x",
				Brought: []box.FetchedFile{{Path: "go.mod", How: "fields require"}, {Path: "go.sum", How: "new"}},
				Ingest:  box.IngestResult{Copied: 3, Kept: 1, Replaced: 2},
			}},
			want: extension.BoxFetchOutcome{
				Ran: 2, Output: "go: downloading x",
				Brought: []extension.BoxFetchedFile{{Path: "go.mod", How: "fields require"}, {Path: "go.sum", How: "new"}},
				Copied:  3, Kept: 1, Replaced: 2,
			},
		},
		{
			name: "a failed command, with nothing brought back",
			host: stubHost{outcome: box.FetchOutcome{Run: box.FetchRunResult{Ran: 0, Failed: "npm install", Exit: 1}, Output: "ENOTFOUND"}},
			want: extension.BoxFetchOutcome{Failed: "npm install", Exit: 1, Output: "ENOTFOUND"},
		},
		{
			name: "a run the box host could not answer is an error",
			host: stubHost{runErr: errors.New("box: the box host closed without answering the fetch.run request")},
			err:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := boxFetcher{h: &tc.host}
			got, err := b.RunFetch(context.Background(), "0123456789abcdef")
			if (err != nil) != tc.err {
				t.Fatalf("RunFetch error %v, want an error %t", err, tc.err)
			}
			if tc.host.gotID != "0123456789abcdef" {
				t.Errorf("the box host got id %q", tc.host.gotID)
			}
			if !tc.err && !reflect.DeepEqual(got, tc.want) {
				t.Errorf("RunFetch = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A drop passes its id on and its error back.
func TestBoxFetcherDropPassesTheID(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool // an error comes back
	}{
		{name: "dropped", want: false},
		{name: "the box host refused", err: errors.New("box: fetch: busy"), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &stubHost{dropErr: tc.err}
			err := boxFetcher{h: h}.DropFetch(context.Background(), "fedcba9876543210")
			if (err != nil) != tc.want {
				t.Errorf("DropFetch error %v, want an error %t", err, tc.want)
			}
			if h.gotID != "fedcba9876543210" {
				t.Errorf("the box host got id %q", h.gotID)
			}
		})
	}
}

// Without an executor there is no box to fetch for, so the session's Env
// offers no BoxFetcher.
func TestBoxFetcherOfNoExecutorIsNil(t *testing.T) {
	if got := boxFetcherOf(nil); got != nil {
		t.Errorf("boxFetcherOf(nil) = %v, want nil", got)
	}
}

// With the policy off, box_fetch is not offered: the facts claim's rewrite,
// which carries the prepared fetch, is applied only with a policy, so every
// call would be refused.
func TestBoxFetcherWithNoPolicyIsNil(t *testing.T) {
	e := &sessionEnv{s: &Session{opts: Options{Executor: &Executor{}}}}
	if got := e.BoxFetcher(); got != nil {
		t.Errorf("BoxFetcher with no policy = %v, want nil", got)
	}
}
