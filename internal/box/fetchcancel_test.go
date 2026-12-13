package box

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRunPreparedFetchCancelledBeforeTheBringBack checks that a fetch whose
// context is cancelled once its download has ended brings nothing back and
// runs no ingest: the error says so, and the fetch's directory goes.
func TestRunPreparedFetchCancelledBeforeTheBringBack(t *testing.T) {
	const sum = "example.com/dep v1.0.0 h1:abc=\n"
	ctx := context.Background()
	p := newFJProject(t)
	ecos := fjEcos(fjFetch())
	r := &fjRunner{result: `{"ran":1}`, goSum: sum, ingestOut: `{"copied":2}`}
	c := fjClient(t, r)
	pr, err := c.PrepareFetch(ctx, p.state, ecos, FetchRequest{Ecosystem: "go", Dir: p.repo})
	if err != nil {
		t.Fatalf("PrepareFetch: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	out, err := c.RunPreparedFetch(cancelled, p.state, ecos, pr.ID)
	if err == nil || !strings.Contains(err.Error(), "cancelled before the bring-back") || !errors.Is(err, context.Canceled) {
		t.Fatalf("RunPreparedFetch error = %v, want the fetch cancelled before the bring-back", err)
	}
	if len(out.Brought) != 0 {
		t.Errorf("brought = %+v, want nothing brought back", out.Brought)
	}
	if r.ingests != 0 {
		t.Errorf("ingests = %d, want none after a cancel", r.ingests)
	}
	if _, err := os.Stat(filepath.Join(p.clone, "go.sum")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the clone's go.sum was written after a cancel: %v", err)
	}
	if _, err := os.Stat(fetchDir(p.state, pr.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the fetch's directory is left behind: %v", err)
	}
}

// TestRunPreparedFetchCleansUpAfterTheIngest checks that the fetch's
// containers are removed after its ingest, whether the ingest succeeded or was
// cancelled while it ran: the clean-up uses a context that the cancel does
// not reach, so it runs after the cancel.
func TestRunPreparedFetchCleansUpAfterTheIngest(t *testing.T) {
	const ingestOut = `{"copied":2,"kept":0,"replaced":0}`
	cases := []struct {
		name         string
		cancelIngest bool // the ingest's context is cancelled while it runs, and it fails
		wantErr      string
	}{
		{name: "an ingest that succeeds"},
		{name: "an ingest cancelled while it runs", cancelIngest: true, wantErr: "the caches were not filled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p := newFJProject(t)
			ecos := fjEcos(fjFetch())
			r := &fjRunner{result: `{"ran":1}`, goSum: "example.com/dep v1.0.0 h1:abc=\n", output: "done\n", ingestOut: ingestOut}
			if tc.cancelIngest {
				r.onIngest = cancel
				r.ingestErr = context.Canceled
			}
			c := fjClient(t, r)
			f := c.Runner.(*fake)
			pr, err := c.PrepareFetch(ctx, p.state, ecos, FetchRequest{Ecosystem: "go", Dir: p.repo})
			if err != nil {
				t.Fatalf("PrepareFetch: %v", err)
			}
			_, err = c.RunPreparedFetch(ctx, p.state, ecos, pr.ID)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("RunPreparedFetch: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("RunPreparedFetch error = %v, want one with %q", err, tc.wantErr)
			}
			// The download's clean-up is one listing, and the clean-up after the
			// ingest is the second: the last two calls are that clean-up.
			if got := f.verbs(); len(got) < 2 || got[len(got)-2] != "ps fetch" || got[len(got)-1] != "network ls fetch" {
				t.Errorf("the calls end %q, want the fetch's clean-up last", got)
			}
			listings := 0
			for _, v := range f.verbs() {
				if v == "ps fetch" {
					listings++
				}
			}
			if listings != 2 {
				t.Errorf("the fetch's containers were listed %d times, want 2: the download's clean-up and the ingest's", listings)
			}
			if r.ingests != 1 {
				t.Errorf("ingests = %d, want 1", r.ingests)
			}
		})
	}
}

// cancelingDocker is a fake docker whose call of verb v cancels the context
// it is called with, as a requester that goes away does, and then fails as a
// call with a cancelled context does.
type cancelingDocker struct {
	*fake
	verb   string
	cancel context.CancelFunc
}

// Docker is the fake's Docker, with the cancel and the failure at verb.
func (c cancelingDocker) Docker(ctx context.Context, args ...string) ([]byte, error) {
	if verb(args) == c.verb {
		c.cancel()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.fake.Docker(ctx, args...)
}

// TestUpFetchCleansUpAfterACancel checks that a fetch whose context is
// cancelled while its sidecar starts is still taken down: the clean-up runs
// on a context the cancel does not reach.
func TestUpFetchCleansUpAfterACancel(t *testing.T) {
	m := fetchTestManifest()
	hosts := []string{"registry.npmjs.org"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fake{answers: map[string][]answer{"network inspect": {{out: "172.31.0.0/16 \n"}}}}
	c := &Client{Runner: cancelingDocker{fake: f, verb: "run proxy", cancel: cancel}}
	_, err := c.upFetch(ctx, m, hosts, t.TempDir())
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("upFetch error = %v, want the cancel", err)
	}
	got := f.verbs()
	if len(got) < 2 || got[len(got)-2] != "ps fetch" || got[len(got)-1] != "network ls fetch" {
		t.Errorf("docker calls = %q, want the fetch taken down after the cancel", got)
	}
}

// TestCancelOnClose checks that a fetch request's context is cancelled when
// its requester closes the connection, and not before: the daemon's
// connection is tested with a pipe, as a fetch's own run is too long to
// block a test on.
func TestCancelOnClose(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelOnClose(server, cancel)
	select {
	case <-ctx.Done():
		t.Fatal("the fetch was cancelled while its requester was connected")
	case <-time.After(50 * time.Millisecond):
	}
	client.Close()
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the fetch was not cancelled when its requester closed the connection")
	}
}
