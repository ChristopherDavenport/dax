package boxfetch

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/facts/factspolicy"
	"github.com/ChristopherDavenport/dax/policy"
)

// fakeFetcher is a BoxFetcher that answers what it is given and records each
// call it gets. A plan says the fetch reaches hosts and is otherwise the
// call's own; planErr makes every plan fail; fetchErr makes every fetch fail.
type fakeFetcher struct {
	hosts    []string
	planErr  error
	result   workspace.FetchResult
	fetchErr error
	plans    []extension.BoxFetch
	fetches  []extension.BoxFetch
}

func (f *fakeFetcher) PlanFetch(_ context.Context, b extension.BoxFetch) (extension.BoxFetchPlan, error) {
	f.plans = append(f.plans, b)
	if f.planErr != nil {
		return extension.BoxFetchPlan{}, f.planErr
	}
	return extension.BoxFetchPlan{Ecosystem: b.Ecosystem, Dir: b.Dir, Add: b.Add, Hosts: f.hosts}, nil
}

func (f *fakeFetcher) Fetch(_ context.Context, b extension.BoxFetch) (workspace.FetchResult, error) {
	f.fetches = append(f.fetches, b)
	return f.result, f.fetchErr
}

// execute runs box_fetch over f with args, as the policy allowed the call,
// and returns its text.
func execute(f extension.BoxFetcher, args string) (string, error) {
	res, err := tool(f).Execute(context.Background(), agenttool.Call{Args: json.RawMessage(args)})
	return res.Output.String(), err
}

// claimOf is the facts claim of box_fetch over f for args, which the policy
// reads before the call runs.
func claimOf(t *testing.T, f extension.BoxFetcher, args string) agenttool.Facts {
	t.Helper()
	got, _, err := agenttool.FactsOf(context.Background(), tool(f), json.RawMessage(args))
	if err != nil {
		t.Fatalf("the claim of %s: %v", args, err)
	}
	return got
}

// The claim plans the fetch the call would run and says the question: the
// ecosystem, the directory and packages the call names, and the hosts the
// fetch reaches. It has no rewrite, so the call runs as the model wrote it.
func TestBoxFetchFactsClaim(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      string
		hosts     []string
		planErr   error
		wantErr   bool
		wantArgs  string
		wantText  string
		wantPlans []extension.BoxFetch
	}{
		{
			name:      "the question shows the call's dependencies, packages and hosts",
			args:      `{"ecosystem":"go","dir":"app","add":["golang.org/x/sync@v0.25.0"]}`,
			hosts:     []string{"proxy.golang.org", "sum.golang.org"},
			wantArgs:  `{"ecosystem":"go","dir":"app","add":["golang.org/x/sync@v0.25.0"]}`,
			wantText:  "fetch go dependencies in app, adding golang.org/x/sync@v0.25.0, reaching proxy.golang.org, sum.golang.org",
			wantPlans: []extension.BoxFetch{{Ecosystem: "go", Dir: "app", Add: []string{"golang.org/x/sync@v0.25.0"}}},
		},
		{
			name:      "no directory, no packages and no host reads as the project and reaching no host",
			args:      `{"ecosystem":"npm"}`,
			wantArgs:  `{"ecosystem":"npm"}`,
			wantText:  "fetch npm dependencies, reaching no host",
			wantPlans: []extension.BoxFetch{{Ecosystem: "npm"}},
		},
		{
			name:      "a dot directory is the project, and the ecosystem and directory are cleaned",
			args:      `{"ecosystem":" npm ","dir":"./web/"}`,
			wantArgs:  `{"ecosystem":" npm ","dir":"./web/"}`,
			wantText:  "fetch npm dependencies in web, reaching no host",
			wantPlans: []extension.BoxFetch{{Ecosystem: "npm", Dir: "web"}},
		},
		{
			name:      "a plan error is the question, and the call says it cannot be prepared",
			args:      `{"ecosystem":"go","dir":"/elsewhere"}`,
			planErr:   errors.New(`fetch directory "/elsewhere" is not local to the location`),
			wantArgs:  `{"ecosystem":"go","dir":"/elsewhere"}`,
			wantText:  `box_fetch cannot be prepared: fetch directory "/elsewhere" is not local to the location`,
			wantPlans: []extension.BoxFetch{{Ecosystem: "go", Dir: "/elsewhere"}},
		},
		{name: "no ecosystem is refused before anything is planned", args: `{"dir":"app"}`, wantErr: true},
		{name: "a blank ecosystem is refused before anything is planned", args: `{"ecosystem":"  "}`, wantErr: true},
		{name: "a key in another case is refused before anything is planned", args: `{"ecosystem":"go","DIR":"app"}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFetcher{hosts: tc.hosts, planErr: tc.planErr}
			got, _, err := agenttool.FactsOf(context.Background(), tool(f), json.RawMessage(tc.args))
			if (err != nil) != tc.wantErr {
				t.Fatalf("the claim's error %v, want an error %t", err, tc.wantErr)
			}
			if !slices.EqualFunc(f.plans, tc.wantPlans, planEqual) {
				t.Errorf("planned %+v, want %+v", f.plans, tc.wantPlans)
			}
			if tc.wantErr {
				return
			}
			if len(got.Calls) != 1 || got.Calls[0].Tool != "" || string(got.Calls[0].Args) != tc.wantArgs || got.Calls[0].Text != tc.wantText {
				t.Errorf("the claim's calls are %+v, want one call of this tool with args %s and text %q", got.Calls, tc.wantArgs, tc.wantText)
			}
			if got.Rewrite != nil {
				t.Errorf("the claim rewrites to %s, want none", got.Rewrite)
			}
		})
	}
}

// planEqual is whether two fetches the claim planned are the same.
func planEqual(a, b extension.BoxFetch) bool {
	return a.Ecosystem == b.Ecosystem && a.Dir == b.Dir && slices.Equal(a.Add, b.Add)
}

// A call the policy allowed runs the fetch its arguments name, and the
// result is the report. The fetch is planned by the claim and not again by
// the run; the run fetches exactly what it was given.
func TestBoxFetchReport(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    string
		result  workspace.FetchResult
		fetchEr error
		want    string
		wantErr bool
		wantRun extension.BoxFetch
	}{
		{
			name: "a failed fetch says so, with the end of its output",
			args: `{"ecosystem":"go","dir":"app"}`,
			result: workspace.FetchResult{
				Failed: "go mod download", Exit: 1, Output: "dial tcp: lookup proxy.example: no such host",
			},
			want:    "The fetch failed: go mod download (exit 1); nothing came back.\nOutput (last part):\ndial tcp: lookup proxy.example: no such host",
			wantRun: extension.BoxFetch{Ecosystem: "go", Dir: "app"},
		},
		{
			name:    "a failed fetch with no output says nothing more",
			args:    `{"ecosystem":"npm"}`,
			result:  workspace.FetchResult{Failed: "npm ci", Exit: 2},
			want:    "The fetch failed: npm ci (exit 2); nothing came back.",
			wantRun: extension.BoxFetch{Ecosystem: "npm"},
		},
		{
			name: "files, diffs and caches come back, then the offline step",
			args: `{"ecosystem":"go","dir":"app","add":["lodash@4"]}`,
			result: workspace.FetchResult{
				Ran:   true,
				Files: []string{"app/go.mod", "app/go.sum"},
				Diffs: []workspace.FileDiff{
					{Path: "app/go.mod", Diff: "@@ -1 +1 @@\n-go 1.25\n+go 1.26\n"},
					{Diff: "[more diffs not shown: 2 files]"},
				},
				Caches: []workspace.FetchCache{
					{Name: "modules", Brought: 3, Bytes: 4096},
					{Name: "build", Brought: 1, Bytes: 10, Incomplete: true, Notes: []string{"a socket was left out", "a device was left out"}},
					{Name: "tools", Err: "disk full"},
				},
			},
			want: "Fetched go in app.\n" +
				"Brought back: app/go.mod, app/go.sum\n" +
				"Diff of app/go.mod:\n@@ -1 +1 @@\n-go 1.25\n+go 1.26\n" +
				"[more diffs not shown: 2 files]\n" +
				"Cache modules: 3 entries, 4096 bytes\n" +
				"Cache build: 1 entries, 10 bytes, incomplete: a socket was left out; a device was left out\n" +
				"Cache tools: not brought: disk full\n" +
				"Now run the offline step in the box.",
			wantRun: extension.BoxFetch{Ecosystem: "go", Dir: "app", Add: []string{"lodash@4"}},
		},
		{
			name: "nothing changed and no directory names the project",
			args: `{"ecosystem":"cargo"}`,
			result: workspace.FetchResult{
				Ran:    true,
				Caches: []workspace.FetchCache{{Name: "registry", Brought: 0}},
			},
			want:    "Fetched cargo.\nNo file changed.\nCache registry: 0 entries, 0 bytes\nNow run the offline step in the box.",
			wantRun: extension.BoxFetch{Ecosystem: "cargo"},
		},
		{
			name:    "a fetch that ran nothing says so",
			args:    `{"ecosystem":"uv"}`,
			result:  workspace.FetchResult{},
			want:    "Nothing ran.",
			wantRun: extension.BoxFetch{Ecosystem: "uv"},
		},
		{
			name:    "a fetch the place refuses is a tool error",
			args:    `{"ecosystem":"go"}`,
			fetchEr: errors.New("checkout: place p1 has ended"),
			wantErr: true,
			wantRun: extension.BoxFetch{Ecosystem: "go"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFetcher{result: tc.result, fetchErr: tc.fetchEr}
			got, err := execute(f, tc.args)
			if (err != nil) != tc.wantErr {
				t.Fatalf("the error %v, want an error %t", err, tc.wantErr)
			}
			if len(f.fetches) != 1 || !planEqual(f.fetches[0], tc.wantRun) {
				t.Errorf("fetched %+v, want one fetch %+v", f.fetches, tc.wantRun)
			}
			if tc.wantErr {
				return
			}
			if got != tc.want {
				t.Errorf("the report is\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

// The schema names the three keys and nothing else, and the arguments are
// decoded with those keys exactly as written: a key the schema does not name
// is refused, whatever its case, and so is a value of the wrong type.
func TestBoxFetchDecodesExactKeys(t *testing.T) {
	var schemaObj struct {
		Required             []string `json:"required"`
		AdditionalProperties bool     `json:"additionalProperties"`
		Properties           map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		t.Fatalf("the schema is not JSON: %v", err)
	}
	var names []string
	for k := range schemaObj.Properties {
		names = append(names, k)
	}
	slices.Sort(names)
	if want := []string{"add", "dir", "ecosystem"}; !slices.Equal(names, want) {
		t.Errorf("the schema names %v, want %v", names, want)
	}
	if !slices.Equal(schemaObj.Required, []string{"ecosystem"}) || schemaObj.AdditionalProperties {
		t.Errorf("the schema requires %v and additionalProperties %t, want ecosystem only and false", schemaObj.Required, schemaObj.AdditionalProperties)
	}

	for _, tc := range []struct {
		name string
		args string
		err  bool
	}{
		{name: "the ecosystem alone", args: `{"ecosystem":"go"}`},
		{name: "every key", args: `{"ecosystem":"go","dir":"app","add":["lodash@4"]}`},
		{name: "a fetch_id is not a key", args: `{"ecosystem":"go","fetch_id":"0123456789abcdef"}`, err: true},
		{name: "a key the schema does not name", args: `{"ecosystem":"go","version":"1.26"}`, err: true},
		{name: "a key in another case", args: `{"ecosystem":"go","DIR":"app"}`, err: true},
		{name: "packages as one string", args: `{"ecosystem":"go","add":"lodash"}`, err: true},
		{name: "an empty object is refused as no ecosystem", args: `{}`, err: true},
		{name: "no arguments at all is refused as no ecosystem", args: ``, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFetcher{}
			_, err := execute(f, tc.args)
			if (err != nil) != tc.err {
				t.Errorf("box_fetch %s: error %v, want an error %t", tc.args, err, tc.err)
			}
			if tc.err && len(f.fetches) != 0 {
				t.Errorf("box_fetch %s fetched %v, want nothing", tc.args, f.fetches)
			}
		})
	}
}

// fakeEnv is the Env the Kit option sees in a test: only its BoxFetcher is
// called.
type fakeEnv struct {
	extension.Env
	f extension.BoxFetcher
}

func (e fakeEnv) BoxFetcher() extension.BoxFetcher { return e.f }

// The tool is offered only where the session has a BoxFetcher: in a process
// box, the one tool; otherwise none. It has no rule of its own, so the policy
// asks as it does for any extension's tool; a user's allow rule lets it run
// unasked, and a user's deny turns it off.
func TestBoxFetchKitAndPolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    extension.BoxFetcher
		want int
	}{
		{name: "no box, no tool", f: nil, want: 0},
		{name: "a box's place offers the tool", f: &fakeFetcher{}, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts, err := New().Kit(fakeEnv{f: tc.f})
			if err != nil {
				t.Fatal(err)
			}
			if len(opts) != tc.want {
				t.Errorf("Kit gives %d options, want %d", len(opts), tc.want)
			}
		})
	}

	e := New()
	if e.Name != Name || !slices.Equal(e.Owns, []string{Tool}) || !slices.Equal(e.PersonOnly, []string{Tool}) {
		t.Errorf("the extension is %q owning %v and person only %v, want %q owning and person only %s", e.Name, e.Owns, e.PersonOnly, Name, Tool)
	}
	if _, ok := e.Origins[Tool]; !ok {
		t.Errorf("the origins do not name %s", Tool)
	}
	if len(e.Policy.Allow)+len(e.Policy.Ask)+len(e.Policy.Deny) != 0 {
		t.Errorf("the extension ships rules %+v, want none", e.Policy)
	}
	for _, tc := range []struct {
		name string
		edit func(*policy.Settings)
		want agentturn.ToolAction
	}{
		{"no rules: the person is asked", nil, agentturn.Defer},
		{"the user's allow lets it run unasked", func(s *policy.Settings) { s.User.Allow = []string{Tool} }, agentturn.Allow},
		{"the user's deny turns it off", func(s *policy.Settings) { s.User.Deny = []string{Tool} }, agentturn.Block},
		{"the project's ask", func(s *policy.Settings) { s.Project.Ask = []string{Tool} }, agentturn.Defer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := policy.Settings{Builtin: true}
			if tc.edit != nil {
				tc.edit(&s)
			}
			p, err := policy.Build(s)
			if err != nil {
				t.Fatal(err)
			}
			ms, err := factspolicy.Matchers([]agenttool.Tool{tool(&fakeFetcher{})}, []string{Tool}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			eng, err := agentpolicy.Build(p, ms)
			if err != nil {
				t.Fatal(err)
			}
			args := `{"ecosystem":"go","add":["lodash@4"]}`
			call := &openresponses.FunctionCall{Name: Tool, Arguments: args, CallID: "c1"}
			v, err := eng.Would(context.Background(), agentturn.ToolCallInfo{Call: call, Args: json.RawMessage(args), Batch: []*openresponses.FunctionCall{call}})
			if err != nil {
				t.Fatal(err)
			}
			if v.Action != tc.want {
				t.Errorf("%s: %v (%s), want %v", Tool, v.Action, v.Reason, tc.want)
			}
		})
	}
}

// The claim's question reads the same whatever the policy is asked: each
// reading plans the call again and reports the same hosts, and nothing is
// fetched by a claim.
func TestBoxFetchClaimRunsNothing(t *testing.T) {
	f := &fakeFetcher{hosts: []string{"registry.npmjs.org"}}
	const call = `{"ecosystem":"npm","add":["lodash@4"]}`
	first := claimOf(t, f, call)
	second := claimOf(t, f, call)
	if first.Calls[0].Text != second.Calls[0].Text || !strings.Contains(first.Calls[0].Text, "reaching registry.npmjs.org") {
		t.Errorf("the readings say %q and %q, want the same question naming the host", first.Calls[0].Text, second.Calls[0].Text)
	}
	if len(f.plans) != 2 || len(f.fetches) != 0 {
		t.Errorf("planned %d times and fetched %d, want 2 plans and no fetch", len(f.plans), len(f.fetches))
	}
}
