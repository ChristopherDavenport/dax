package box

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// testDir is a new directory name under a new temporary directory.
func testDir(t *testing.T, name string) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

// fetchTestDownload is a valid download for box dax-app-12345678, whose fetch
// runs one command in the scratch copy's sub/dir.
func fetchTestDownload(t *testing.T) Download {
	t.Helper()
	return Download{
		Manifest: fetchTestManifest(),
		Scratch:  testDir(t, "scratch"),
		Staging:  testDir(t, "staging"),
		Out:      testDir(t, "out"),
		Dir:      "sub/dir",
		Fetch: Fetch{
			Hosts: []string{"proxy.golang.org:443"},
			Env:   map[string]string{"GOMODCACHE": "{staging}/mod"},
			Run:   []Step{{Alternatives: [][]string{{"go", "mod", "download"}}}},
		},
		Add: []string{"example.com/x@v1.0.0"},
	}
}

// TestDownloadArgv checks the exact arguments of a download container under
// runsc, Kata and runc, with and without the box's memory bound: detached
// with no log and no --rm, the proxy, the fetch network, the bounds, the
// three directories and dax, the output file, and nothing else mounted.
func TestDownloadArgv(t *testing.T) {
	cases := []struct {
		name    string
		runtime string
		memory  string   // the box's memory, "" for none
		cpu     bool     // Kata's CPU bound is given
		mem     []string // the memory bound the box gives, when it has one
		ulimit  bool     // the process limit is given, which a sandbox needs
	}{
		{name: "runsc", runtime: "runsc", ulimit: true},
		{name: "kata", runtime: "kata", cpu: true, ulimit: true},
		{name: "runc", runtime: "runc"},
		{name: "runsc with memory", runtime: "runsc", memory: "4g", mem: []string{"--memory", "4g", "--memory-swap", "4g"}, ulimit: true},
		{name: "kata with memory", runtime: "kata", memory: "4g", cpu: true, mem: []string{"--annotation", "io.katacontainers.config.hypervisor.default_memory=4096"}, ulimit: true},
		{name: "runc with memory", runtime: "runc", memory: "4g", mem: []string{"--memory", "4g", "--memory-swap", "4g"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := fetchTestManifest()
			m.Runtime = tc.runtime
			m.Memory = tc.memory
			d := Download{Manifest: m, Scratch: "/s", Staging: "/st", Out: "/o"}
			want := []string{
				"run", "-d", "--log-driver", "none", "--runtime", tc.runtime,
				"--user", "1000:1000",
				"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only",
				"--tmpfs", "/tmp:exec", "--tmpfs", "/home/dax:exec,mode=1777",
				"-e", "HOME=/home/dax",
				"--label", "dax.box.fetch=dax-app-12345678",
				"-e", "HTTP_PROXY=http://172.31.0.2:3128", "-e", "HTTPS_PROXY=http://172.31.0.2:3128",
				"-e", "http_proxy=http://172.31.0.2:3128", "-e", "https_proxy=http://172.31.0.2:3128",
				"-e", "NO_PROXY=localhost,127.0.0.1", "-e", "no_proxy=localhost,127.0.0.1",
				"-e", "NODE_USE_ENV_PROXY=1",
				"--network", "dax-app-12345678-fetch-net",
			}
			if tc.cpu {
				want = append(want, cpuArgs(tc.runtime, 0)...)
			}
			want = append(want, tc.mem...)
			want = append(want, "--pids-limit", "1024")
			if tc.ulimit {
				want = append(want, "--ulimit", "nproc=1024:1024")
			}
			want = append(want,
				"-v", "/s:/dax/scratch", "-v", "/st:/dax/staging", "-v", "/o:/dax/out",
				"-v", "/host/dax:/usr/local/bin/dax:ro",
				"golang:1.26-bookworm", "/usr/local/bin/dax", "box", "fetch-run",
				"--plan", "/dax/out/plan.json", "--result", "/dax/out/result.json", "--output", "/dax/out/output.txt",
			)
			if got := downloadArgv(m, "172.31.0.2", d); !reflect.DeepEqual(got, want) {
				t.Errorf("downloadArgv =\n%q\nwant\n%q", got, want)
			}
		})
	}
}

// TestRunDownload checks that a download writes its plan, makes the fetch's
// network and sidecar, starts its container detached, waits for it, reads the
// result and the output it left, and removes the fetch's network and
// containers whatever the container did, the wait included.
func TestRunDownload(t *testing.T) {
	const id = "0123456789abcdef"
	cases := []struct {
		name       string
		runErr     error  // docker run's error: no container
		id         string // what docker run -d printed
		exit       string // what docker wait printed
		waitErr    error  // docker wait's error
		result     string // result.json the container writes, "" for none
		output     string // output.txt the container writes, "" for none
		outputLink string // a link the container makes at output.txt, "" for none
		wantRun    FetchRunResult
		wantOut    string
		wantErr    string
	}{
		{
			name:    "a download that succeeds",
			id:      id + "\n",
			exit:    "0\n",
			result:  `{"ran":2}`,
			output:  "one\ntwo\n",
			wantRun: FetchRunResult{Ran: 2},
			wantOut: "one\ntwo\n",
		},
		{
			name:    "failed commands are a result and no error",
			id:      id + "\n",
			exit:    "0\n",
			result:  `{"ran":1,"failed":"go mod download","exit":1}`,
			output:  "boom\n",
			wantRun: FetchRunResult{Ran: 1, Failed: "go mod download", Exit: 1},
			wantOut: "boom\n",
		},
		{
			name:    "a container that exits otherwise still leaves its result",
			id:      id + "\n",
			exit:    "1\n",
			result:  `{"ran":1}`,
			wantRun: FetchRunResult{Ran: 1},
		},
		{
			name:    "an output that was never written is empty",
			id:      id + "\n",
			exit:    "0\n",
			result:  `{"ran":1}`,
			wantRun: FetchRunResult{Ran: 1},
		},
		{
			name:    "an output longer than the limit keeps its last bytes",
			id:      id + "\n",
			exit:    "0\n",
			result:  `{"ran":1}`,
			output:  "head" + strings.Repeat("x", fetchOutputLimit),
			wantRun: FetchRunResult{Ran: 1},
			wantOut: strings.Repeat("x", fetchOutputLimit),
		},
		{
			name:       "an output that is a link is refused",
			id:         id + "\n",
			exit:       "0\n",
			result:     `{"ran":1}`,
			outputLink: "/etc/hostname",
			wantErr:    "not a regular file",
		},
		{
			name:    "a container that cannot run is an error",
			runErr:  errors.New("the daemon went away"),
			wantErr: "the daemon went away",
		},
		{
			name:    "a container with no result is an error",
			id:      id + "\n",
			exit:    "0\n",
			wantErr: "result.json",
		},
		{
			name:    "a wait that fails with no result is an error",
			id:      id + "\n",
			waitErr: errors.New("wait broke"),
			wantErr: "wait broke",
		},
		{
			name:    "docker printing no container id is an error",
			id:      "\n",
			wantErr: "no container id",
		},
		{
			name:    "a result that does not read is an error",
			id:      id + "\n",
			exit:    "0\n",
			result:  "not json",
			wantErr: "its result",
		},
		{
			name:    "a result larger than its limit is refused",
			id:      id + "\n",
			exit:    "0\n",
			result:  strings.Repeat(" ", fetchResultLimit) + `{"ran":1}`,
			wantErr: "its result",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := fetchTestDownload(t)
			f := &fake{answers: map[string][]answer{"network inspect": {{out: "172.31.0.0/16\n"}}}}
			var argv, waitArgv []string
			state := t.TempDir()
			c := &Client{Runner: f, StateDir: state, runFetch: func(_ context.Context, a []string) ([]byte, error) {
				if a[0] == "wait" {
					waitArgv = a
					return []byte(tc.exit), tc.waitErr
				}
				argv = a
				if tc.result != "" {
					if err := os.WriteFile(filepath.Join(d.Out, "result.json"), []byte(tc.result), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if tc.output != "" {
					if err := os.WriteFile(filepath.Join(d.Out, "output.txt"), []byte(tc.output), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if tc.outputLink != "" {
					if err := os.Symlink(tc.outputLink, filepath.Join(d.Out, "output.txt")); err != nil {
						t.Fatal(err)
					}
				}
				return []byte(tc.id), tc.runErr
			}}
			res, err := c.RunDownload(context.Background(), d)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("RunDownload: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("RunDownload error = %v, want one with %q", err, tc.wantErr)
			}
			if tc.wantErr == "" {
				if !reflect.DeepEqual(res.Run, tc.wantRun) {
					t.Errorf("run = %+v, want %+v", res.Run, tc.wantRun)
				}
				if string(res.Output) != tc.wantOut {
					t.Errorf("output = %q, want %q", res.Output, tc.wantOut)
				}
			}
			// The container's id is what docker wait is given, when docker ran it.
			if tc.runErr == nil && tc.id != "\n" && !reflect.DeepEqual(waitArgv, []string{"wait", id}) {
				t.Errorf("wait argv = %q, want wait %s", waitArgv, id)
			}
			// The plan: the commands in the scratch copy's sub/dir, with the entry's
			// variables, mode 0600.
			data, err := os.ReadFile(filepath.Join(d.Out, "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			var plan FetchPlan
			if err := json.Unmarshal(data, &plan); err != nil {
				t.Fatal(err)
			}
			if plan.Dir != "/dax/scratch/sub/dir" || !reflect.DeepEqual(plan.Env, d.Fetch.Environ("/dax/staging")) || !reflect.DeepEqual(plan.Commands, d.Fetch.Commands(d.Add)) {
				t.Errorf("plan = %+v", plan)
			}
			fi, err := os.Stat(filepath.Join(d.Out, "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Errorf("plan.json mode = %v, want 0600", fi.Mode().Perm())
			}
			if argv == nil {
				t.Fatal("the container did not run")
			}
			if !reflect.DeepEqual(argv, downloadArgv(d.Manifest, "172.31.0.2", d)) {
				t.Errorf("container argv = %q", argv)
			}
			// The fetch's network and sidecar were made, and the fetch cleaned up.
			if !slices.Contains(f.verbs(), "run proxy") {
				t.Errorf("no sidecar in %q", f.verbs())
			}
			// The sidecar's rules are in the box's state directory, which the
			// download container does not mount, so its commands cannot rewrite them.
			rules := filepath.Join(state, d.Manifest.Box, "fetch-rules")
			if got := f.call("run proxy"); !slices.Contains(got, rules+":"+RulesMount+":ro") {
				t.Errorf("sidecar argv = %q, want the rules from %s", got, rules)
			}
			if r, err := ReadRules(filepath.Join(rules, RulesFile)); err != nil || r.Internet != InternetAllow {
				t.Errorf("rules = %+v, %v", r, err)
			}
			if v := f.verbs(); len(v) < 2 || v[len(v)-2] != "ps fetch" || v[len(v)-1] != "network ls fetch" {
				t.Errorf("the fetch was not cleaned up: %q", v)
			}
		})
	}
}

// TestRunDownloadRefuses checks the arguments a download refuses, each before
// any docker call.
func TestRunDownloadRefuses(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(d *Download)
		err    string
	}{
		{name: "a relative scratch", mutate: func(d *Download) { d.Scratch = "scratch" }, err: "absolute directory"},
		{name: "a missing staging directory", mutate: func(d *Download) { d.Staging = filepath.Join(d.Out, "nope") }, err: "existing directory"},
		{name: "a colon in the out directory", mutate: func(d *Download) { d.Out = filepath.Join(d.Out, "a:b") }, err: "colon or a comma"},
		{name: "a comma in the scratch directory", mutate: func(d *Download) { d.Scratch = filepath.Join(d.Scratch, "a,b") }, err: "colon or a comma"},
		{name: "a dir that goes up", mutate: func(d *Download) { d.Dir = "../x" }, err: "clean path"},
		{name: "a dir that goes up in the middle", mutate: func(d *Download) { d.Dir = "a/../../x" }, err: "clean path"},
		{name: "an absolute dir", mutate: func(d *Download) { d.Dir = "/etc" }, err: "clean path"},
		{name: "no command runs with this add", mutate: func(d *Download) { d.Fetch = Fetch{Hosts: []string{"x.example"}} }, err: "no command of the entry runs with this add"},
		{name: "a manifest with no image", mutate: func(d *Download) { d.Manifest.Image = "" }, err: "needs the box's name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := fetchTestDownload(t)
			tc.mutate(&d)
			f := &fake{}
			c := &Client{Runner: f, StateDir: t.TempDir(), runFetch: func(context.Context, []string) ([]byte, error) {
				t.Error("a refused download ran its container")
				return nil, nil
			}}
			if _, err := c.RunDownload(context.Background(), d); err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("RunDownload error = %v, want one with %q", err, tc.err)
			}
			if len(f.calls) != 0 {
				t.Errorf("docker was called: %q", f.calls)
			}
		})
	}
}

// ingestTestManifest is a box whose go caches are mounted as volumes, and
// whose npm cache is the other ecosystem's.
func ingestTestManifest() Manifest {
	m := fetchTestManifest()
	m.Caches = []BoxCache{
		{Eco: "go", Name: "mod", At: "/home/dax/go/pkg/mod", Volume: "dax-app-ov-3"},
		{Eco: "go", Name: "build", At: "/home/dax/.cache/go-build", Volume: "dax-app-ov-4"},
		{Eco: "npm", Name: "cache", At: "/home/dax/.npm", Volume: "dax-app-ov-5"},
	}
	return m
}

// TestRunIngestArgv checks the exact arguments of the ingest container under
// runsc and Kata, with the box's memory bound: no network, the box's caches as
// volumes, the staging directory read-only, and dax, and the plan it reads.
func TestRunIngestArgv(t *testing.T) {
	cases := []struct {
		name    string
		runtime string
		cpu     bool
		mem     []string
	}{
		{name: "runsc", runtime: "runsc", mem: []string{"--memory", "4g", "--memory-swap", "4g"}},
		{name: "kata", runtime: "kata", cpu: true, mem: []string{"--annotation", "io.katacontainers.config.hypervisor.default_memory=4096"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := ingestTestManifest()
			m.Runtime = tc.runtime
			m.Memory = "4g"
			staging, out := testDir(t, "staging"), testDir(t, "out")
			if err := os.Mkdir(filepath.Join(staging, "mod"), 0o755); err != nil {
				t.Fatal(err)
			}
			f := &fake{}
			var argv []string
			c := &Client{Runner: f, runFetch: func(_ context.Context, a []string) ([]byte, error) {
				argv = a
				return []byte("{\"copied\":3,\"kept\":1,\"replaced\":1}\n"), nil
			}}
			if _, err := c.RunIngest(context.Background(), IngestRun{Manifest: m, Eco: "go", Staging: staging, Out: out}); err != nil {
				t.Fatalf("RunIngest: %v", err)
			}
			want := []string{
				"run", "--rm", "--runtime", tc.runtime,
				"--user", "1000:1000",
				"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only",
				"--tmpfs", "/tmp:exec", "--tmpfs", "/home/dax:exec,mode=1777",
				"-e", "HOME=/home/dax",
				"--label", "dax.box.fetch=dax-app-12345678",
				"--network", "none",
			}
			if tc.cpu {
				want = append(want, cpuArgs(tc.runtime, 0)...)
			}
			want = append(want, tc.mem...)
			want = append(want,
				"--mount", "type=volume,src=dax-app-ov-3,dst=/home/dax/go/pkg/mod",
				"-v", staging+":/dax/staging:ro", "-v", out+":/dax/out:ro",
				"-v", "/host/dax:/usr/local/bin/dax:ro",
				"golang:1.26-bookworm", "/usr/local/bin/dax", "box", "ingest", "--plan", "/dax/out/ingest.json",
			)
			if !reflect.DeepEqual(argv, want) {
				t.Errorf("ingest argv =\n%q\nwant\n%q", argv, want)
			}
		})
	}
}

// TestRunIngest checks that an ingest copies only its ecosystem's caches that
// the download left, writes the plan with their replace patterns, and parses
// the result the container printed.
func TestRunIngest(t *testing.T) {
	m := ingestTestManifest()
	staging, out := testDir(t, "staging"), testDir(t, "out")
	for _, d := range []string{"mod", "cache"} {
		if err := os.Mkdir(filepath.Join(staging, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &Client{Runner: &fake{}, runFetch: func(context.Context, []string) ([]byte, error) {
		return []byte("copying\n{\"copied\":3,\"kept\":1,\"replaced\":1}\n"), nil
	}}
	res, err := c.RunIngest(context.Background(), IngestRun{
		Manifest: m, Eco: "go", Staging: staging, Out: out,
		Replace: map[string][]string{"mod": {"index/**"}},
	})
	if err != nil {
		t.Fatalf("RunIngest: %v", err)
	}
	if want := (IngestResult{Copied: 3, Kept: 1, Replaced: 1}); res != want {
		t.Errorf("result = %+v, want %+v", res, want)
	}
	data, err := os.ReadFile(filepath.Join(out, "ingest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var plan IngestPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	want := IngestPlan{Caches: []IngestCache{{From: "/dax/staging/mod", To: "/home/dax/go/pkg/mod", Replace: []string{"index/**"}}}}
	if !reflect.DeepEqual(plan, want) {
		t.Errorf("plan = %+v, want %+v", plan, want)
	}
}

// TestRunIngestWithNothingToCopy checks that an ingest with no cache of its
// ecosystem left by the download makes no container.
func TestRunIngestWithNothingToCopy(t *testing.T) {
	cases := []struct {
		name  string
		eco   string
		stage []string // the staging directories the download left
	}{
		{name: "the ecosystem's caches were not left", eco: "go", stage: []string{"cache"}},
		{name: "the ecosystem has no caches in the box", eco: "rust", stage: []string{"mod", "cache"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			staging, out := testDir(t, "staging"), testDir(t, "out")
			for _, d := range tc.stage {
				if err := os.Mkdir(filepath.Join(staging, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			f := &fake{}
			c := &Client{Runner: f, runFetch: func(context.Context, []string) ([]byte, error) {
				t.Error("an ingest with nothing to copy ran its container")
				return nil, nil
			}}
			res, err := c.RunIngest(context.Background(), IngestRun{Manifest: ingestTestManifest(), Eco: tc.eco, Staging: staging, Out: out})
			if err != nil || res != (IngestResult{}) {
				t.Errorf("RunIngest = %+v, %v; want nothing", res, err)
			}
			if len(f.calls) != 0 {
				t.Errorf("docker was called: %q", f.calls)
			}
		})
	}
}
