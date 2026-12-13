package box

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// validFetch is a fetch section that passes every check, to vary.
func validFetch() Fetch {
	return Fetch{
		Hosts:     []string{"example.com"},
		Manifests: []string{"go.mod"},
		Run:       steps([]string{"go", "mod", "download"}),
	}
}

// steps is a run of one command per step.
func steps(cmds ...[]string) []Step {
	out := make([]Step, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, Step{Alternatives: [][]string{c}})
	}
	return out
}

func TestShippedFetch(t *testing.T) {
	for _, name := range []string{"cargo", "go", "npm", "pnpm", "uv"} {
		t.Run(name, func(t *testing.T) {
			e := shipped(t, name)
			if e.Fetch == nil {
				t.Fatal("no fetch section")
			}
			if err := e.Fetch.check(); err != nil {
				t.Fatalf("check: %v", err)
			}
			b, err := json.Marshal(e.Fetch)
			if err != nil {
				t.Fatal(err)
			}
			var back Fetch
			if err := json.Unmarshal(b, &back); err != nil {
				t.Fatalf("read back %s: %v", b, err)
			}
			if !reflect.DeepEqual(back, *e.Fetch) {
				t.Errorf("round trip of %s gave %+v, want %+v", b, back, *e.Fetch)
			}
		})
	}
}

func TestStepJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want [][]string
		err  bool
	}{
		{name: "one command", in: `["go","get","--","{add}"]`, want: [][]string{{"go", "get", "--", "{add}"}}},
		{name: "alternatives", in: `[["pnpm","add","--","{add}"],["pnpm","install"]]`, want: [][]string{{"pnpm", "add", "--", "{add}"}, {"pnpm", "install"}}},
		{name: "a number", in: `5`, err: true},
		{name: "a string", in: `"go"`, err: true},
		{name: "null", in: `null`, err: true},
		{name: "an object", in: `{"go":1}`, err: true},
		{name: "mixed shapes", in: `[["go"],"x"]`, err: true},
		{name: "a command holding an array", in: `["go",["x"]]`, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Step
			err := json.Unmarshal([]byte(tc.in), &s)
			if tc.err {
				if err == nil {
					t.Fatalf("read %+v, want an error", s)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(s.Alternatives, tc.want) {
				t.Fatalf("read %+v, want %v", s.Alternatives, tc.want)
			}
			b, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tc.in {
				t.Errorf("marshal gave %s, want %s", b, tc.in)
			}
		})
	}
}

func TestFetchCheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Fetch)
		err    string // a substring of the error; empty for none
	}{
		{name: "a valid section"},
		{name: "a host with a port", mutate: func(f *Fetch) { f.Hosts = []string{"proxy.golang.org:443"} }},
		{name: "two hosts, one with an inner hyphen", mutate: func(f *Fetch) { f.Hosts = []string{"a-b.example.com", "x.io"} }},
		{name: "no hosts", mutate: func(f *Fetch) { f.Hosts = nil }, err: "hosts"},
		{name: "a wildcard host", mutate: func(f *Fetch) { f.Hosts = []string{"*.example.com"} }, err: `"*.example.com"`},
		{name: "a label starting with a hyphen", mutate: func(f *Fetch) { f.Hosts = []string{"-x.example.com"} }, err: `"-x.example.com"`},
		{name: "a label ending with a hyphen", mutate: func(f *Fetch) { f.Hosts = []string{"x-.example.com"} }, err: `"x-.example.com"`},
		{name: "a single label", mutate: func(f *Fetch) { f.Hosts = []string{"example"} }, err: `"example"`},
		{name: "an upper-case letter", mutate: func(f *Fetch) { f.Hosts = []string{"Example.com"} }, err: `"Example.com"`},
		{name: "an empty label", mutate: func(f *Fetch) { f.Hosts = []string{"a..com"} }, err: `"a..com"`},
		{name: "an IPv4 address", mutate: func(f *Fetch) { f.Hosts = []string{"10.0.0.1"} }, err: `"10.0.0.1"`},
		{name: "an IPv4 address with a port", mutate: func(f *Fetch) { f.Hosts = []string{"10.0.0.1:443"} }, err: `"10.0.0.1:443"`},
		{name: "an IPv6 literal", mutate: func(f *Fetch) { f.Hosts = []string{"[::1]:443"} }, err: `"[::1]:443"`},
		{name: "a bare IPv6 address", mutate: func(f *Fetch) { f.Hosts = []string{"::1"} }, err: `"::1"`},
		{name: "a port of zero", mutate: func(f *Fetch) { f.Hosts = []string{"example.com:0"} }, err: `"example.com:0"`},
		{name: "a port past 65535", mutate: func(f *Fetch) { f.Hosts = []string{"example.com:65536"} }, err: `"example.com:65536"`},
		{name: "a port that is not a number", mutate: func(f *Fetch) { f.Hosts = []string{"example.com:https"} }, err: `"example.com:https"`},
		{name: "an empty port", mutate: func(f *Fetch) { f.Hosts = []string{"example.com:"} }, err: `"example.com:"`},
		{name: "port 80", mutate: func(f *Fetch) { f.Hosts = []string{"example.com:80"} }},
		{name: "port 8443", mutate: func(f *Fetch) { f.Hosts = []string{"example.com:8443"} }, err: "ports 80 and 443 only"},
		{name: "port 8080 beside 443", mutate: func(f *Fetch) { f.Hosts = []string{"example.com:443", "x.io:8080"} }, err: `"x.io:8080"`},

		{name: "manifests with a sub-directory pattern", mutate: func(f *Fetch) { f.Manifests = []string{"go.mod", "**/go.mod", ".python-version"} }},
		{name: "no manifests", mutate: func(f *Fetch) { f.Manifests = nil }, err: "manifests"},
		{name: "** alone", mutate: func(f *Fetch) { f.Manifests = []string{"**"} }, err: `"**"`},
		{name: "*.env", mutate: func(f *Fetch) { f.Manifests = []string{"*.env"} }, err: `"*.env"`},
		{name: "a/b", mutate: func(f *Fetch) { f.Manifests = []string{"a/b"} }, err: `"a/b"`},
		{name: "..", mutate: func(f *Fetch) { f.Manifests = []string{".."} }, err: `".."`},
		{name: ".", mutate: func(f *Fetch) { f.Manifests = []string{"."} }, err: `"."`},
		{name: "**/ with no name", mutate: func(f *Fetch) { f.Manifests = []string{"**/"} }, err: `"**/"`},
		{name: "**/*.env", mutate: func(f *Fetch) { f.Manifests = []string{"**/*.env"} }, err: `"**/*.env"`},
		{name: "**/a/b", mutate: func(f *Fetch) { f.Manifests = []string{"**/a/b"} }, err: `"**/a/b"`},
		{name: "a question mark", mutate: func(f *Fetch) { f.Manifests = []string{"a?b"} }, err: `"a?b"`},
		{name: "a bracket", mutate: func(f *Fetch) { f.Manifests = []string{"[x]"} }, err: `"[x]"`},
		{name: "a backslash", mutate: func(f *Fetch) { f.Manifests = []string{`a\b`} }, err: "manifests"},

		{name: "a stub glob", mutate: func(f *Fetch) { f.Stubs = []string{"**/*.rs"} }},
		{name: "a stub of only *", mutate: func(f *Fetch) { f.Stubs = []string{"**/*"} }, err: `"**/*"`},
		{name: "a stub with no **/", mutate: func(f *Fetch) { f.Stubs = []string{"*.rs"} }, err: `"*.rs"`},
		{name: "a stub of **/ alone", mutate: func(f *Fetch) { f.Stubs = []string{"**/"} }, err: `"**/"`},
		{name: "a stub with ?", mutate: func(f *Fetch) { f.Stubs = []string{"**/a?"} }, err: `"**/a?"`},
		{name: "a stub with a bracket", mutate: func(f *Fetch) { f.Stubs = []string{"**/[x]"} }, err: `"**/[x]"`},
		{name: "a stub with a separator", mutate: func(f *Fetch) { f.Stubs = []string{"**/a/b"} }, err: `"**/a/b"`},

		{name: "an env value with staging", mutate: func(f *Fetch) { f.Env = map[string]string{"A": "{staging}/mod"} }},
		{name: "two staging placeholders", mutate: func(f *Fetch) { f.Env = map[string]string{"A": "{staging}/{staging}"} }},
		{name: "an env placeholder that is not staging", mutate: func(f *Fetch) { f.Env = map[string]string{"A": "{home}/x"} }, err: `"{home}/x"`},
		{name: "a lone brace in an env value", mutate: func(f *Fetch) { f.Env = map[string]string{"A": "a}b"} }, err: `"a}b"`},
		{name: "an env name that is not a name", mutate: func(f *Fetch) { f.Env = map[string]string{"a-b": "x"} }, err: `"a-b"`},

		{name: "an empty run", mutate: func(f *Fetch) { f.Run = nil }, err: "run"},
		{name: "an empty step", mutate: func(f *Fetch) { f.Run = []Step{{}} }, err: "run step 1"},
		{name: "an empty command", mutate: func(f *Fetch) { f.Run = steps([]string{}) }, err: "empty command"},
		{name: "an empty program", mutate: func(f *Fetch) { f.Run = steps([]string{"", "x"}) }, err: "first element"},
		{name: "{add} as the program", mutate: func(f *Fetch) { f.Run = steps([]string{"{add}"}) }, err: "first element"},
		{name: "a brace in the program", mutate: func(f *Fetch) { f.Run = steps([]string{"go{x}"}) }, err: "go{x}"},
		{name: "{add} not after --", mutate: func(f *Fetch) { f.Run = steps([]string{"go", "get", "{add}"}) }, err: "right after --"},
		{name: "two placeholders", mutate: func(f *Fetch) { f.Run = steps([]string{"x", "--", "{add}", "{add?}"}) }, err: "at most one"},
		{name: "{add} inside an element", mutate: func(f *Fetch) { f.Run = steps([]string{"go", "get", "--x={add}"}) }, err: "--x={add}"},
		{name: "{home} in run", mutate: func(f *Fetch) { f.Run = steps([]string{"go", "get", "--", "{home}"}) }, err: `"{home}"`},
		{name: "{add} after --", mutate: func(f *Fetch) { f.Run = steps([]string{"go", "get", "--", "{add}"}) }},
		{name: "{add?} after --", mutate: func(f *Fetch) { f.Run = steps([]string{"npm", "install", "--", "{add?}"}) }},
		{name: "an alternative that is empty", mutate: func(f *Fetch) {
			f.Run = []Step{{Alternatives: [][]string{{"go", "mod"}, {}}}}
		}, err: "empty command"},

		{name: "a valid ingest command", mutate: func(f *Fetch) { f.Ingest = [][]string{{"cp", "-a", "x", "y"}} }},
		{name: "an empty ingest command", mutate: func(f *Fetch) { f.Ingest = [][]string{{}} }, err: "ingest"},
		{name: "a placeholder in an ingest command", mutate: func(f *Fetch) { f.Ingest = [][]string{{"cp", "{add}"}} }, err: "no placeholders"},

		{name: "a back whole pattern of **", mutate: func(f *Fetch) { f.Back.Whole = []string{"**"} }, err: `"**"`},
		{name: "a back json_fields key with a separator", mutate: func(f *Fetch) { f.Back.JSONFields = map[string][]string{"a/b": {"x"}} }, err: `"a/b"`},
		{name: "a back json_fields member that is empty", mutate: func(f *Fetch) {
			f.Back.JSONFields = map[string][]string{"**/package.json": {""}}
		}, err: "non-empty member name"},

		{name: "a valid refuse", mutate: func(f *Fetch) {
			f.Refuse = Refusal{Exists: []string{"**/.pnpmfile.cjs"}, Contains: map[string][]string{"pnpm-workspace.yaml": {"pnpmfile"}}}
		}},
		{name: "a refuse exists pattern with ..", mutate: func(f *Fetch) { f.Refuse.Exists = []string{"../x"} }, err: `"../x"`},
		{name: "a refuse contains key with a wildcard", mutate: func(f *Fetch) {
			f.Refuse.Contains = map[string][]string{"*.yaml": {"x"}}
		}, err: `"*.yaml"`},
		{name: "a refuse contains string that is empty", mutate: func(f *Fetch) {
			f.Refuse.Contains = map[string][]string{"pnpm-workspace.yaml": {""}}
		}, err: "non-empty string"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := validFetch()
			if tc.mutate != nil {
				tc.mutate(&f)
			}
			err := f.check()
			if tc.err == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("error %v, want one containing %q", err, tc.err)
			}
		})
	}
}

func TestChoose(t *testing.T) {
	pnpm := Step{Alternatives: [][]string{
		{"pnpm", "add", "--", "{add}"},
		{"pnpm", "install"},
	}}
	for _, tc := range []struct {
		name string
		step Step
		add  []string
		want []string // nil when the step is skipped
		ok   bool
	}{
		{name: "{add} with no add skips the step", step: Step{Alternatives: [][]string{{"go", "get", "--", "{add}"}}}},
		{name: "{add} takes each entry as its own argument", step: Step{Alternatives: [][]string{{"go", "get", "--", "{add}"}}},
			add: []string{"a b", "--git=x"}, want: []string{"go", "get", "--", "a b", "--git=x"}, ok: true},
		{name: "{add?} with no add expands to nothing", step: Step{Alternatives: [][]string{{"npm", "install", "--", "{add?}"}}},
			want: []string{"npm", "install", "--"}, ok: true},
		{name: "{add?} with an add", step: Step{Alternatives: [][]string{{"npm", "install", "--", "{add?}"}}},
			add: []string{"left-pad"}, want: []string{"npm", "install", "--", "left-pad"}, ok: true},
		{name: "a command with no placeholder is itself", step: Step{Alternatives: [][]string{{"go", "mod", "download", "all"}}},
			add: []string{"x"}, want: []string{"go", "mod", "download", "all"}, ok: true},
		{name: "pnpm picks add when add is given", step: pnpm, add: []string{"x"}, want: []string{"pnpm", "add", "--", "x"}, ok: true},
		{name: "pnpm picks install when add is empty", step: pnpm, want: []string{"pnpm", "install"}, ok: true},
		{name: "no alternative satisfied", step: Step{Alternatives: [][]string{{"a", "--", "{add}"}, {"b", "--", "{add}"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.step.Choose(tc.add)
			if ok != tc.ok {
				t.Fatalf("Choose ok is %v, want %v", ok, tc.ok)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Choose gave %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCommands(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry string
		add   []string
		want  [][]string
	}{
		{name: "go with no add skips go get", entry: "go",
			want: [][]string{{"go", "mod", "download", "all"}}},
		{name: "go with an add", entry: "go", add: []string{"golang.org/x/net@v0.1.0"},
			want: [][]string{{"go", "get", "--", "golang.org/x/net@v0.1.0"}, {"go", "mod", "download", "all"}}},
		{name: "npm with no add keeps install, its flags and the --", entry: "npm",
			want: [][]string{{"npm", "install", "--package-lock-only", "--ignore-scripts", "--"}, {"npm", "ci", "--ignore-scripts"}}},
		{name: "npm with an add keeps the add entries after the --", entry: "npm", add: []string{"left-pad", "--git=x"},
			want: [][]string{{"npm", "install", "--package-lock-only", "--ignore-scripts", "--", "left-pad", "--git=x"}, {"npm", "ci", "--ignore-scripts"}}},
		{name: "pnpm with no add installs the lockfile", entry: "pnpm",
			want: [][]string{{"pnpm", "install", "--lockfile-only", "--ignore-scripts", "--ignore-pnpmfile"}, {"pnpm", "fetch", "--ignore-pnpmfile"}}},
		{name: "pnpm with an add, which stays after the --", entry: "pnpm", add: []string{"--git=x"},
			want: [][]string{{"pnpm", "add", "--ignore-scripts", "--ignore-pnpmfile", "--", "--git=x"}, {"pnpm", "fetch", "--ignore-pnpmfile"}}},
		{name: "uv with no add locks, then syncs", entry: "uv",
			want: [][]string{{"uv", "lock"}, {"uv", "sync", "--frozen", "--no-install-workspace", "--all-packages", "--all-extras", "--all-groups"}}},
		{name: "uv with an add", entry: "uv", add: []string{"requests"},
			want: [][]string{{"uv", "add", "--no-sync", "--", "requests"}, {"uv", "sync", "--frozen", "--no-install-workspace", "--all-packages", "--all-extras", "--all-groups"}}},
		{name: "cargo with an add", entry: "cargo", add: []string{"serde"},
			want: [][]string{{"cargo", "add", "--", "serde"}, {"cargo", "fetch"}}},
		{name: "cargo with no add skips cargo add", entry: "cargo",
			want: [][]string{{"cargo", "fetch"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := shipped(t, tc.entry)
			if e.Fetch == nil {
				t.Fatal("no fetch section")
			}
			if got := e.Fetch.Commands(tc.add); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Commands gave %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEnviron(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fetch   Fetch
		staging string
		want    []string
	}{
		{
			name:    "go's variables, with staging in its cache paths",
			fetch:   *shipped(t, "go").Fetch,
			staging: "/stage",
			want:    []string{"GOCACHE=/tmp/gocache", "GOFLAGS=-modcacherw", "GOMODCACHE=/stage/mod", "GOPROXY=https://proxy.golang.org", "GOSUMDB=sum.golang.org", "GOTOOLCHAIN=local"},
		},
		{
			name:    "sorted by name, not by the whole NAME=value text",
			fetch:   Fetch{Env: map[string]string{"A1": "x", "A": "y"}},
			staging: "/s",
			want:    []string{"A=y", "A1=x"},
		},
		{
			name:    "no variables",
			fetch:   Fetch{},
			staging: "/s",
			want:    []string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.fetch.Environ(tc.staging); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Environ gave %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMatchManifest(t *testing.T) {
	for _, tc := range []struct {
		pattern, rel string
		want         bool
	}{
		{"go.mod", "go.mod", true},
		{"go.mod", "a/go.mod", false},
		{"go.mod", "go.mod.bak", false},
		{"**/go.mod", "go.mod", true},
		{"**/go.mod", "a/b/go.mod", true},
		{"**/go.mod", "go.mod/x", false},
		{"**/go.mod", "a/go.sum", false},
		{"**/go.mod", "xgo.mod", false},
		{"**/package.json", "web/package.json", true},
	} {
		if got := MatchManifest(tc.pattern, tc.rel); got != tc.want {
			t.Errorf("MatchManifest(%q, %q) = %v, want %v", tc.pattern, tc.rel, got, tc.want)
		}
	}
}

func TestMatchStub(t *testing.T) {
	for _, tc := range []struct {
		pattern, rel string
		want         bool
	}{
		{"**/*.rs", "lib.rs", true},
		{"**/*.rs", "src/bin/x.rs", true},
		{"**/*.rs", "src/lib.rs.bak", false},
		{"**/*.rs", "src/rs", false},
		{"**/*.rs", "x.rs/y", false},
		{"**/lib?", "src/lib1", true},
		{"*.rs", "lib.rs", false},
	} {
		if got := MatchStub(tc.pattern, tc.rel); got != tc.want {
			t.Errorf("MatchStub(%q, %q) = %v, want %v", tc.pattern, tc.rel, got, tc.want)
		}
	}
}
