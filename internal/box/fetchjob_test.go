package box

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fjProject is a box with one clone, for the fetch tests. The user's
// repository at repo holds a committed go.mod; the clone at clone is the same
// repository with that file edited and not committed.
type fjProject struct {
	state, repo, clone string
	m                  Manifest
}

// newFJProject makes a fjProject, with its manifest written to its state
// directory.
func newFJProject(t *testing.T) fjProject {
	t.Helper()
	gitEnv(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	gitRun(t, base, "init", "--quiet", "-b", "main", repo)
	commit(t, repo, "go.mod", "module example.com/app\n")
	clone := filepath.Join(base, "clone")
	gitRun(t, base, "init", "--quiet", "-b", "main", clone)
	commit(t, clone, "go.mod", "module example.com/app\n")
	writeFile(t, clone, "go.mod", "module example.com/app\n\nrequire example.com/dep v1.0.0\n")
	state := t.TempDir()
	m := Manifest{
		Box:     "dax-app-12345678",
		Image:   "golang:1.26-bookworm",
		Runtime: "runsc",
		UID:     1000,
		GID:     1000,
		Binary:  "/host/dax",
		Repos:   []RepoClone{{Path: repo, Clone: clone}},
		Caches:  []BoxCache{{Eco: "go", Name: "mod", At: "/home/dax/go/pkg/mod", Volume: "dax-app-ov-0"}},
	}
	if err := WriteManifest(state, m); err != nil {
		t.Fatal(err)
	}
	return fjProject{state: state, repo: repo, clone: clone, m: m}
}

// fjFetch is the go entry's fetch section the tests use: one download command,
// and the two manifests come back whole.
func fjFetch() Fetch {
	return Fetch{
		Hosts:     []string{"proxy.golang.org"},
		Manifests: []string{"go.mod", "go.sum"},
		Run:       []Step{{Alternatives: [][]string{{"go", "mod", "download"}}}},
		Back:      Back{Whole: []string{"go.mod", "go.sum"}},
	}
}

// fjEcos is the ecosystems the tests use: go, with its fetch and one cache,
// and npm, which cannot fetch.
func fjEcos(f Fetch) map[string]Ecosystem {
	return map[string]Ecosystem{
		"go":  {Caches: []Cache{{Name: "mod", Dir: CacheDir{Path: "/home/dax/go/pkg/mod"}}}, Fetch: &f},
		"npm": {Caches: []Cache{{Name: "cache", Dir: CacheDir{Path: "/home/dax/.npm"}}}},
	}
}

// fjClient is a Client over the fake docker, whose download and ingest
// containers are r.
func fjClient(t *testing.T, r *fjRunner) *Client {
	t.Helper()
	return &Client{
		Runner:   &fake{answers: map[string][]answer{"network inspect": {{out: "172.31.0.0/16\n"}}}},
		StateDir: t.TempDir(),
		runFetch: r.run,
	}
}

// fjRunner is the fetch's two containers and their wait. The download writes
// result as its result.json, when goSum is set a go.sum into its scratch copy,
// and output as its output.txt, and docker run prints its id. docker wait
// prints 0. The ingest prints ingestOut, or fails with ingestErr; onIngest,
// when set, runs first.
type fjRunner struct {
	result    string
	goSum     string
	output    string
	ingestOut string
	ingestErr error
	onIngest  func()
	downloads int
	ingests   int
}

// fjContainerID is the id docker run -d prints for the download in the fake.
const fjContainerID = "0123456789abcdef\n"

// run is the runFetch seam: it tells the containers apart by their exact
// arguments.
func (r *fjRunner) run(_ context.Context, argv []string) ([]byte, error) {
	switch {
	case argv[0] == "wait":
		return []byte("0\n"), nil
	case slices.Contains(argv, "fetch-run"):
		r.downloads++
		if err := os.WriteFile(filepath.Join(fjMount(argv, "/dax/out"), "result.json"), []byte(r.result), 0o600); err != nil {
			return nil, err
		}
		if r.goSum != "" {
			if err := os.WriteFile(filepath.Join(fjMount(argv, "/dax/scratch"), "go.sum"), []byte(r.goSum), 0o600); err != nil {
				return nil, err
			}
		}
		if err := os.WriteFile(filepath.Join(fjMount(argv, "/dax/out"), "output.txt"), []byte(r.output), 0o600); err != nil {
			return nil, err
		}
		return []byte(fjContainerID), nil
	case slices.Contains(argv, "ingest"):
		r.ingests++
		if r.onIngest != nil {
			r.onIngest()
		}
		return []byte(r.ingestOut), r.ingestErr
	}
	return nil, fmt.Errorf("an unexpected container: %q", argv)
}

// fjMount is the host directory mounted at target in argv.
func fjMount(argv []string, target string) string {
	for _, a := range argv {
		if dir, ok := strings.CutSuffix(a, ":"+target); ok {
			return dir
		}
	}
	return ""
}

// TestPrepareFetch checks what a fetch prepares for the go entry: the question,
// the commands, the hosts, the difference of go.mod from HEAD, the job it
// leaves that round-trips, the staging directory of each cache and the
// fetch's directory of its own.
func TestPrepareFetch(t *testing.T) {
	ctx := context.Background()
	p := newFJProject(t)
	c := &Client{Runner: &fake{}}
	got, err := c.PrepareFetch(ctx, p.state, fjEcos(fjFetch()), FetchRequest{Ecosystem: "go", Dir: p.repo})
	if err != nil {
		t.Fatalf("PrepareFetch: %v", err)
	}
	if !fetchIDPattern.MatchString(got.ID) {
		t.Errorf("ID = %q, want 16 lowercase hex digits", got.ID)
	}
	if got.Ecosystem != "go" || got.Repo != p.repo || got.Dir != "." {
		t.Errorf("prepared %q in %q at %q, want go in %q at \".\"", got.Ecosystem, got.Repo, got.Dir, p.repo)
	}
	if want := [][]string{{"go", "mod", "download"}}; !reflect.DeepEqual(got.Commands, want) {
		t.Errorf("Commands = %q, want %q", got.Commands, want)
	}
	if !slices.Equal(got.Hosts, []string{"proxy.golang.org"}) {
		t.Errorf("Hosts = %q", got.Hosts)
	}
	if len(got.Diffs) != 1 || got.Diffs[0].Path != "go.mod" || got.Diffs[0].Lines == 0 || got.Diffs[0].Truncated {
		t.Fatalf("Diffs = %+v, want one inline difference of go.mod", got.Diffs)
	}
	if !strings.Contains(got.Diffs[0].Text, "+require example.com/dep v1.0.0") {
		t.Errorf("the difference of go.mod = %q", got.Diffs[0].Text)
	}
	for _, want := range []string{
		"Fetch go packages for " + p.repo + "?",
		"with network to proxy.golang.org, holding only these manifests:",
		"  $ go mod download",
		"--- go.mod (",
		"+require example.com/dep v1.0.0",
	} {
		if !strings.Contains(got.Text, want) {
			t.Errorf("Text lacks %q:\n%s", want, got.Text)
		}
	}
	lines := strings.Split(strings.TrimSuffix(got.Text, "\n"), "\n")
	if last := lines[len(lines)-1]; last != "Anything the box wrote into these manifests leaves this machine." {
		t.Errorf("the last line of Text = %q", last)
	}

	// The fetch's directory: the only one, named by the ID, with the job and
	// the staging directory of the cache.
	ents, err := os.ReadDir(filepath.Join(p.state, "fetch"))
	if err != nil || len(ents) != 1 || ents[0].Name() != got.ID {
		t.Fatalf("fetch directory = %q, %v; want the one ID %s", ents, err, got.ID)
	}
	dir := fetchDir(p.state, got.ID)
	if fi, err := os.Stat(filepath.Join(dir, "staging", "mod")); err != nil || !fi.IsDir() {
		t.Errorf("the staging directory of the cache: %v", err)
	}
	fi, err := os.Stat(filepath.Join(dir, "out", "job.json"))
	if err != nil {
		t.Fatalf("job.json: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("job.json mode = %v, want 0600", fi.Mode().Perm())
	}
	data, err := os.ReadFile(filepath.Join(dir, "out", "job.json"))
	if err != nil {
		t.Fatal(err)
	}
	var job fetchJob
	if err := json.Unmarshal(data, &job); err != nil {
		t.Fatalf("job.json does not read back: %v", err)
	}
	if job.Repo != p.repo || job.Clone != p.clone || job.Dir != "." || job.Snap.Root != p.clone {
		t.Errorf("job = %+v, want repo %s, clone %s, dir .", job, p.repo, p.clone)
	}
	copied, err := os.ReadFile(filepath.Join(dir, "scratch", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if job.Snap.Files["go.mod"] != contentSum(copied) {
		t.Errorf("the snapshot's sum of go.mod = %q, want the scratch copy's", job.Snap.Files["go.mod"])
	}
	if len(job.Snap.Stubs) != 0 {
		t.Errorf("stubs = %q, want none", job.Snap.Stubs)
	}
}

// TestPrepareFetchDirMapping checks which repository a dir belongs to, and
// its directory relative to that repository.
func TestPrepareFetchDirMapping(t *testing.T) {
	m := Manifest{Repos: []RepoClone{{Path: "/w/app"}, {Path: "/w/app/nested"}, {Path: "/w/other"}}}
	cases := []struct {
		name, dir string
		wantPath  string // "" when no repository holds dir
		wantRel   string
	}{
		{name: "the root", dir: "/w/app", wantPath: "/w/app", wantRel: "."},
		{name: "a subdirectory", dir: "/w/app/sub/x", wantPath: "/w/app", wantRel: "sub/x"},
		{name: "a nested repository picks the deeper clone", dir: "/w/app/nested/y", wantPath: "/w/app/nested", wantRel: "y"},
		{name: "the root of a nested repository", dir: "/w/app/nested", wantPath: "/w/app/nested", wantRel: "."},
		{name: "a sibling that shares a prefix is outside", dir: "/w/appx", wantPath: ""},
		{name: "outside every repository", dir: "/tmp", wantPath: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rc, rel, err := repoOf(m, tc.dir)
			if tc.wantPath == "" {
				if err == nil || !strings.Contains(err.Error(), "is in no repository the box cloned") {
					t.Errorf("repoOf(%q) error = %v, want none held", tc.dir, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("repoOf(%q): %v", tc.dir, err)
			}
			if rc.Path != tc.wantPath || rel != tc.wantRel {
				t.Errorf("repoOf(%q) = %q, %q; want %q, %q", tc.dir, rc.Path, rel, tc.wantPath, tc.wantRel)
			}
		})
	}
}

// TestPrepareFetchRefuses checks the requests PrepareFetch refuses, each with
// the error it names, and that a refused request leaves no fetch directory.
func TestPrepareFetchRefuses(t *testing.T) {
	cases := []struct {
		name string
		req  FetchRequest
		err  string
	}{
		{name: "an ecosystem that is not there", req: FetchRequest{Ecosystem: "rust", Dir: "/x"}, err: `the ecosystems that can: go`},
		{name: "an ecosystem with no fetch", req: FetchRequest{Ecosystem: "npm", Dir: "/x"}, err: `the ecosystems that can: go`},
		{name: "a relative dir", req: FetchRequest{Ecosystem: "go", Dir: "repo/sub"}, err: "absolute, clean path"},
		{name: "a dir outside every repository", req: FetchRequest{Ecosystem: "go", Dir: "/nowhere/x"}, err: "is in no repository the box cloned"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newFJProject(t)
			c := &Client{Runner: &fake{}}
			_, err := c.PrepareFetch(context.Background(), p.state, fjEcos(fjFetch()), tc.req)
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("PrepareFetch error = %v, want one with %q", err, tc.err)
			}
			if ents, _ := os.ReadDir(filepath.Join(p.state, "fetch")); len(ents) != 0 {
				t.Errorf("a refused request left %d fetch directories", len(ents))
			}
		})
	}
}

// TestPrepareFetchNeedsACommand checks that an entry whose only command needs
// an add is refused when no add is given, and that the fetch directory it
// made is removed.
func TestPrepareFetchNeedsACommand(t *testing.T) {
	p := newFJProject(t)
	f := fjFetch()
	f.Run = []Step{{Alternatives: [][]string{{"go", "get", "--", "{add}"}}}}
	c := &Client{Runner: &fake{}}
	_, err := c.PrepareFetch(context.Background(), p.state, fjEcos(f), FetchRequest{Ecosystem: "go", Dir: p.repo})
	if err == nil || !strings.Contains(err.Error(), "no command of go runs with add") {
		t.Fatalf("PrepareFetch error = %v, want no command with that add", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(p.state, "fetch")); len(ents) != 0 {
		t.Errorf("the refused fetch left %d directories", len(ents))
	}
}

// TestFetchQuestion checks the question's lines for a difference shown
// inline, a cut one, a manifest that did not change, and none at all.
func TestFetchQuestion(t *testing.T) {
	head := []string{
		"Fetch go packages for /r/sub?",
		"It runs, with network to proxy.golang.org, sum.golang.org, holding only these manifests:",
		"  $ go mod download",
		"  $ go mod verify",
	}
	tail := "Anything the box wrote into these manifests leaves this machine."
	hosts := []string{"proxy.golang.org", "sum.golang.org"}
	cmds := [][]string{{"go", "mod", "download"}, {"go", "mod", "verify"}}
	cases := []struct {
		name  string
		diffs []ManifestDiff
		want  []string
	}{
		{
			name:  "an inline difference",
			diffs: []ManifestDiff{{Path: "go.mod", Text: "@@ -1 +1 @@\n-a\n+b\n", Lines: 3}},
			want: append(slices.Clone(head),
				"Changes from HEAD the fetch sends:",
				"--- go.mod (3 lines)",
				"@@ -1 +1 @@",
				"-a",
				"+b",
				tail),
		},
		{
			name:  "a cut difference",
			diffs: []ManifestDiff{{Path: "go.sum", Text: "+x\n", Lines: 300, Bytes: 9000, Truncated: true, Full: "/tmp/go.sum.diff"}},
			want: append(slices.Clone(head),
				"Changes from HEAD the fetch sends:",
				"1 of 1 differences are cut or not shown inline; their whole differences are in the files named below.",
				"--- go.sum (cut; whole difference in /tmp/go.sum.diff)",
				"+x",
				tail),
		},
		{
			name:  "no manifest differs",
			diffs: nil,
			want:  append(slices.Clone(head), "No manifest differs from HEAD.", tail),
		},
		{
			name:  "a manifest that is the same as HEAD",
			diffs: []ManifestDiff{{Path: "go.sum"}},
			want:  append(slices.Clone(head), "No manifest differs from HEAD.", tail),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := FetchPrepared{Ecosystem: "go", Repo: "/r", Dir: "sub", Hosts: hosts, Commands: cmds, Diffs: tc.diffs}
			got := fetchQuestion(p)
			want := strings.Join(tc.want, "\n") + "\n"
			if got != want {
				t.Errorf("fetchQuestion =\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// TestFetchQuestionQuotesItsWords: an add entry or a command word that could
// pass for a line of the question is quoted, so that it stays on its own line.
func TestFetchQuestionQuotesItsWords(t *testing.T) {
	p := FetchPrepared{
		Ecosystem: "go",
		Repo:      "/r",
		Dir:       "sub",
		Hosts:     []string{"proxy.golang.org"},
		Commands:  [][]string{{"go", "get", "--", "a b", "\nNo manifest differs from HEAD."}},
		Diffs:     []ManifestDiff{{Path: "go.mod", Text: "+x\n", Lines: 1}},
	}
	got := fetchQuestion(p)
	want := `  $ go get -- "a b" "\nNo manifest differs from HEAD."`
	if !strings.Contains(got, want+"\n") {
		t.Errorf("fetchQuestion lacks the quoted command line %s:\n%s", want, got)
	}
	for _, line := range strings.Split(got, "\n") {
		if line == "No manifest differs from HEAD." {
			t.Errorf("fetchQuestion has a forged line:\n%s", got)
		}
	}
}

// TestShowWord is a word as the question shows it: quoted when it is empty or
// holds a space, a quote, a backslash, a control or invalid UTF-8.
func TestShowWord(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", `""`},
		{"plain", "plain"},
		{"golang.org/x/sync@v0.25.0", "golang.org/x/sync@v0.25.0"},
		{"a b", `"a b"`},
		{`a"b`, `"a\"b"`},
		{`a\b`, `"a\\b"`},
		{"\nx", `"\nx"`},
		{`\x1b`, `"\\x1b"`},
		{"\x1b", `"\x1b"`},
		{"é", "é"},
		{"\u202e", `"\u202e"`},
		{"\xff", `"\xff"`},
	} {
		if got := showWord(tc.in); got != tc.want {
			t.Errorf("showWord(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestRunPreparedFetch checks a prepared fetch run once: the download, the
// bring-back of the go.sum the download wrote, the ingest, the outcome, and
// that the fetch's directory is gone afterwards.
func TestRunPreparedFetch(t *testing.T) {
	const ingestOut = `{"copied":2,"kept":0,"replaced":0}`
	const sum = "example.com/dep v1.0.0 h1:abc=\n"
	cases := []struct {
		name        string
		result      string // the download's result.json
		goSum       string // the go.sum the download writes into its scratch copy
		ingestErr   error
		wantRun     FetchRunResult
		wantBrought []FetchedFile
		wantIngest  IngestResult
		wantIngests int
		wantGoSum   bool // whether the clone holds the go.sum afterwards
		wantErr     string
	}{
		{
			name:        "a fetch that succeeds",
			result:      `{"ran":1}`,
			goSum:       sum,
			wantRun:     FetchRunResult{Ran: 1},
			wantBrought: []FetchedFile{{Path: "go.sum", How: "new"}},
			wantIngest:  IngestResult{Copied: 2},
			wantIngests: 1,
			wantGoSum:   true,
		},
		{
			name:    "a failed command is a result and brings nothing back",
			result:  `{"ran":0,"failed":"go mod download","exit":1}`,
			goSum:   sum,
			wantRun: FetchRunResult{Failed: "go mod download", Exit: 1},
		},
		{
			name:        "a failed ingest says the manifests came back",
			result:      `{"ran":1}`,
			goSum:       sum,
			ingestErr:   errors.New("the daemon went away"),
			wantRun:     FetchRunResult{Ran: 1},
			wantBrought: []FetchedFile{{Path: "go.sum", How: "new"}},
			wantIngests: 1,
			wantGoSum:   true,
			wantErr:     "the manifests came back, but the caches were not filled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			p := newFJProject(t)
			ecos := fjEcos(fjFetch())
			r := &fjRunner{result: tc.result, goSum: tc.goSum, output: "fetched\n\x1b[2Kdone\n", ingestOut: ingestOut, ingestErr: tc.ingestErr}
			c := fjClient(t, r)
			pr, err := c.PrepareFetch(ctx, p.state, ecos, FetchRequest{Ecosystem: "go", Dir: p.repo})
			if err != nil {
				t.Fatalf("PrepareFetch: %v", err)
			}
			out, err := c.RunPreparedFetch(ctx, p.state, ecos, pr.ID)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("RunPreparedFetch: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("RunPreparedFetch error = %v, want one with %q", err, tc.wantErr)
			}
			if out.Run != tc.wantRun {
				t.Errorf("run = %+v, want %+v", out.Run, tc.wantRun)
			}
			if out.Output != "fetched\n\\x1b[2Kdone\n" {
				t.Errorf("output = %q, want the control sequence shown as an escape", out.Output)
			}
			if !slices.Equal(out.Brought, tc.wantBrought) {
				t.Errorf("brought = %+v, want %+v", out.Brought, tc.wantBrought)
			}
			if out.Ingest != tc.wantIngest {
				t.Errorf("ingest = %+v, want %+v", out.Ingest, tc.wantIngest)
			}
			if r.downloads != 1 || r.ingests != tc.wantIngests {
				t.Errorf("downloads %d, ingests %d; want 1 and %d", r.downloads, r.ingests, tc.wantIngests)
			}
			got, rerr := os.ReadFile(filepath.Join(p.clone, "go.sum"))
			if (rerr == nil) != tc.wantGoSum {
				t.Errorf("the clone's go.sum: %v; want present %v", rerr, tc.wantGoSum)
			}
			if tc.wantGoSum && string(got) != tc.goSum {
				t.Errorf("the clone's go.sum = %q, want %q", got, tc.goSum)
			}
			if _, err := os.Stat(fetchDir(p.state, pr.ID)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the fetch's directory is left behind: %v", err)
			}
		})
	}
}

// TestRunPreparedFetchRefusesABadIDOrAMissingJob checks the ids that are not
// hex digits, and the prepared fetches that are gone, each before any
// container runs.
func TestRunPreparedFetchRefusesABadIDOrAMissingJob(t *testing.T) {
	ctx := context.Background()
	p := newFJProject(t)
	ecos := fjEcos(fjFetch())
	r := &fjRunner{}
	c := fjClient(t, r)
	for _, id := range []string{"", "../x", "0123456789ABCDEF", "0123456789abcde", "0123456789abcdef0"} {
		if _, err := c.RunPreparedFetch(ctx, p.state, ecos, id); err == nil || !strings.Contains(err.Error(), "16 lowercase hex digits") {
			t.Errorf("RunPreparedFetch(%q) error = %v, want the id refused", id, err)
		}
	}
	if _, err := c.RunPreparedFetch(ctx, p.state, ecos, "0123456789abcdef"); err == nil || !strings.Contains(err.Error(), "no prepared fetch") {
		t.Errorf("an unknown id error = %v, want no prepared fetch", err)
	}
	pr, err := c.PrepareFetch(ctx, p.state, ecos, FetchRequest{Ecosystem: "go", Dir: p.repo})
	if err != nil {
		t.Fatal(err)
	}
	if err := DropFetch(p.state, pr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RunPreparedFetch(ctx, p.state, ecos, pr.ID); err == nil || !strings.Contains(err.Error(), "no prepared fetch") {
		t.Errorf("a dropped fetch error = %v, want no prepared fetch", err)
	}
	if r.downloads+r.ingests != 0 {
		t.Errorf("a refused fetch ran a container")
	}
}

// TestRunPreparedFetchRefusesASecondRun checks that a fetch of a box that is
// already running is refused, while the first one runs, and that the first
// one still finishes.
func TestRunPreparedFetchRefusesASecondRun(t *testing.T) {
	ctx := context.Background()
	p := newFJProject(t)
	ecos := fjEcos(fjFetch())
	r := &fjRunner{result: `{"ran":1}`, goSum: "example.com/dep v1.0.0 h1:abc=\n", ingestOut: `{"copied":2}`}
	c := fjClient(t, r)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.runFetch = func(ctx context.Context, argv []string) ([]byte, error) {
		if slices.Contains(argv, "fetch-run") {
			once.Do(func() { close(started) })
			<-release
		}
		return r.run(ctx, argv)
	}
	pr, err := c.PrepareFetch(ctx, p.state, ecos, FetchRequest{Ecosystem: "go", Dir: p.repo})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.RunPreparedFetch(ctx, p.state, ecos, pr.ID)
		done <- err
	}()
	<-started
	_, err = c.RunPreparedFetch(ctx, p.state, ecos, pr.ID)
	close(release)
	if err == nil || !strings.Contains(err.Error(), "a fetch of this box is already running") {
		t.Errorf("the second fetch error = %v, want it refused", err)
	}
	if err := <-done; err != nil {
		t.Errorf("the first fetch: %v", err)
	}
}

// TestRunPreparedFetchRefusesIngestCommands checks that an entry with ingest
// commands is refused before any container runs, and that the fetch is not
// run.
func TestRunPreparedFetchRefusesIngestCommands(t *testing.T) {
	ctx := context.Background()
	p := newFJProject(t)
	pr, err := (&Client{Runner: &fake{}}).PrepareFetch(ctx, p.state, fjEcos(fjFetch()), FetchRequest{Ecosystem: "go", Dir: p.repo})
	if err != nil {
		t.Fatal(err)
	}
	f := fjFetch()
	f.Ingest = [][]string{{"sh", "-c", "true"}}
	f2 := &fake{}
	c := &Client{Runner: f2, StateDir: t.TempDir(), runFetch: func(context.Context, []string) ([]byte, error) {
		t.Error("a refused fetch ran a container")
		return nil, nil
	}}
	_, err = c.RunPreparedFetch(ctx, p.state, fjEcos(f), pr.ID)
	if err == nil || !strings.Contains(err.Error(), "fetch.ingest commands are not supported yet") {
		t.Errorf("RunPreparedFetch error = %v, want the ingest commands refused", err)
	}
	if len(f2.calls) != 0 {
		t.Errorf("docker was called: %q", f2.calls)
	}
}

// TestDropFetch checks that DropFetch removes one prepared fetch and no
// other, that a missing one is no error, and that a bad id is refused;
// DropFetches removes them all.
func TestDropFetch(t *testing.T) {
	state := t.TempDir()
	const a, b = "0123456789abcdef", "fedcba9876543210"
	for _, id := range []string{a, b} {
		if err := os.MkdirAll(filepath.Join(fetchDir(state, id), "out"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := DropFetch(state, a); err != nil {
		t.Fatalf("DropFetch: %v", err)
	}
	if _, err := os.Stat(fetchDir(state, a)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("fetch %s is left behind: %v", a, err)
	}
	if _, err := os.Stat(fetchDir(state, b)); err != nil {
		t.Errorf("fetch %s was removed with another: %v", b, err)
	}
	if err := DropFetch(state, a); err != nil {
		t.Errorf("DropFetch of a missing fetch: %v", err)
	}
	if err := DropFetch(state, "../x"); err == nil || !strings.Contains(err.Error(), "16 lowercase hex digits") {
		t.Errorf("DropFetch of a bad id = %v, want it refused", err)
	}
	if err := DropFetches(state); err != nil {
		t.Fatalf("DropFetches: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "fetch")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the fetch directory is left behind: %v", err)
	}
	if err := DropFetches(state); err != nil {
		t.Errorf("DropFetches again: %v", err)
	}
}

// TestDropFetchRemovesReadOnlyDirectories checks a fetch whose staging cache
// holds read-only directories, as Go's module cache does, is removed whole.
func TestDropFetchRemovesReadOnlyDirectories(t *testing.T) {
	state := t.TempDir()
	const id = "0123456789abcdef"
	mod := filepath.Join(fetchDir(state, id), "staging", "mod", "golang.org", "x", "sync@v0.25.0")
	if err := os.MkdirAll(mod, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod, "go.mod"), []byte("module golang.org/x/sync\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	for d := mod; d != filepath.Join(fetchDir(state, id), "staging"); d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = removeAllWritable(state) })
	if err := DropFetch(state, id); err != nil {
		t.Fatalf("DropFetch: %v", err)
	}
	if _, err := os.Stat(fetchDir(state, id)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("fetch %s is left behind: %v", id, err)
	}
}
