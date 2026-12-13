package boxfetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/facts/factspolicy"
	"github.com/ChristopherDavenport/dax/policy"
)

// prepared is the fetch every fake prepares: go packages for the project
// at /work/app, with the question the box host would write. The fake gives
// each prepare its own id, fetch-01, fetch-02 and so on.
var prepared = extension.BoxFetchPrepared{
	Question:  "Fetch go packages for /work/app?",
	Ecosystem: "go", Repo: "/work", Dir: "app",
}

// noRepo is the box host's refusal of a directory it cloned no repository
// for: the prepare error the failing fakes give.
const noRepo = "box dax-app: dir /elsewhere is in no repository the box cloned"

// fakeFetcher is a BoxFetcher that answers what it is given and records
// each call it gets.
type fakeFetcher struct {
	prepErr  error
	outcome  extension.BoxFetchOutcome
	runErr   error
	dropErr  error
	prepares []extension.BoxFetch
	ran      []string
	dropped  []string
}

func (f *fakeFetcher) PrepareFetch(_ context.Context, b extension.BoxFetch) (extension.BoxFetchPrepared, error) {
	f.prepares = append(f.prepares, b)
	if f.prepErr != nil {
		return extension.BoxFetchPrepared{}, f.prepErr
	}
	p := prepared
	p.ID = fmt.Sprintf("fetch-%02d", len(f.prepares))
	return p, nil
}

func (f *fakeFetcher) RunFetch(_ context.Context, id string) (extension.BoxFetchOutcome, error) {
	f.ran = append(f.ran, id)
	return f.outcome, f.runErr
}

func (f *fakeFetcher) DropFetch(_ context.Context, id string) error {
	f.dropped = append(f.dropped, id)
	return f.dropErr
}

// runClaimed runs args over f in a box whose working directory is root the
// way the session runs a call the policy allowed: the claim first, then the
// call with the claim's rewrite. A claim with no rewrite, one whose prepare
// failed, leaves the call as the model wrote it.
func runClaimed(t *testing.T, f extension.BoxFetcher, root, args string) (string, error) {
	t.Helper()
	tl := tool(f, root)
	got := claimOf(t, tl, args)
	raw := json.RawMessage(args)
	if got.Rewrite != nil {
		raw = got.Rewrite
	}
	return execute(context.Background(), tl, raw)
}

// execute runs tl with args on ctx, as the policy allowed the call.
func execute(ctx context.Context, tl agenttool.Tool, args json.RawMessage) (string, error) {
	res, err := tl.Execute(ctx, agenttool.Call{Args: args})
	return res.Output.String(), err
}

// claimOf is the facts claim of tl for args, which the policy reads before
// the call runs.
func claimOf(t *testing.T, tl agenttool.Tool, args string) agenttool.Facts {
	t.Helper()
	got, _, err := agenttool.FactsOf(context.Background(), tl, json.RawMessage(args))
	if err != nil {
		t.Fatalf("the claim of %s: %v", args, err)
	}
	return got
}

// The claim prepares the fetch the call would run: its question is what the
// person is asked, its Rewrite carries the prepared fetch's id, and the
// args a rule is asked about are the call's own, without the id.
func TestBoxFetchFactsClaim(t *testing.T) {
	for _, tc := range []struct {
		name         string
		args         string
		prepErr      error
		wantErr      bool
		wantArgs     string
		wantText     string
		wantRewrite  bool
		wantPrepares int
	}{
		{
			name:     "the question and the call's own arguments, with the id in the rewrite",
			args:     `{"ecosystem":"go","dir":"/work/app","add":["golang.org/x/sync@v0.25.0"]}`,
			wantArgs: `{"ecosystem":"go","dir":"/work/app","add":["golang.org/x/sync@v0.25.0"]}`,
			wantText: prepared.Question, wantRewrite: true, wantPrepares: 1,
		},
		{
			name:     "a fetch_id the model wrote is replaced, and not asked about",
			args:     `{"ecosystem":"go","fetch_id":"forged"}`,
			wantArgs: `{"ecosystem":"go"}`,
			wantText: prepared.Question, wantRewrite: true, wantPrepares: 1,
		},
		{
			name:         "a prepare error is the question, and nothing is rewritten",
			args:         `{"ecosystem":"go","dir":"/elsewhere"}`,
			prepErr:      errors.New(noRepo),
			wantArgs:     `{"ecosystem":"go","dir":"/elsewhere"}`,
			wantText:     "box_fetch cannot be prepared: " + noRepo,
			wantPrepares: 1,
		},
		{name: "no ecosystem is refused before anything is prepared", args: `{"dir":"/work"}`, wantErr: true},
		{name: "a key in another case is refused before anything is prepared", args: `{"ecosystem":"go","DIR":"/work"}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFetcher{prepErr: tc.prepErr}
			got, _, err := agenttool.FactsOf(context.Background(), tool(f, "/work"), json.RawMessage(tc.args))
			if (err != nil) != tc.wantErr {
				t.Fatalf("the claim's error %v, want an error %t", err, tc.wantErr)
			}
			if len(f.prepares) != tc.wantPrepares {
				t.Errorf("prepared %d times, want %d", len(f.prepares), tc.wantPrepares)
			}
			if tc.wantErr {
				return
			}
			if len(got.Calls) != 1 || got.Calls[0].Tool != "" || string(got.Calls[0].Args) != tc.wantArgs || got.Calls[0].Text != tc.wantText {
				t.Errorf("the claim's calls are %+v, want one of the claimed tool with args %s and text %q", got.Calls, tc.wantArgs, tc.wantText)
			}
			if (got.Rewrite != nil) != tc.wantRewrite {
				t.Fatalf("the rewrite is %s, want one %t", got.Rewrite, tc.wantRewrite)
			}
			if tc.wantRewrite {
				r, err := decode(got.Rewrite)
				if err != nil {
					t.Fatal(err)
				}
				if r.FetchID != "fetch-01" {
					t.Errorf("the rewrite's fetch_id is %q, want the prepared fetch fetch-01", r.FetchID)
				}
			}
		})
	}
}

// A claimed call runs the fetch its claim prepared, and only once: the
// same id again is refused. The run does not prepare a fetch of its own.
func TestBoxFetchRunsTheFetchItsClaimPrepared(t *testing.T) {
	ctx := context.Background()
	f := &fakeFetcher{outcome: extension.BoxFetchOutcome{Ran: 2, Kept: 1}}
	tl := tool(f, "/work")
	got := claimOf(t, tl, `{"ecosystem":"go","dir":"/work/app"}`)

	text, err := execute(ctx, tl, got.Rewrite)
	if err != nil {
		t.Fatalf("the claimed call: %v", err)
	}
	if want := "Fetched go for /work/app: 2 command(s) ran."; !strings.Contains(text, want) {
		t.Errorf("the result is %q, want it to contain %q", text, want)
	}
	if want := []string{"fetch-01"}; !slices.Equal(f.ran, want) {
		t.Errorf("run calls %v, want %v", f.ran, want)
	}
	if len(f.prepares) != 1 {
		t.Errorf("prepared %d times, want the claim's one", len(f.prepares))
	}

	if _, err := execute(ctx, tl, got.Rewrite); err == nil || !strings.Contains(err.Error(), "fetch_id is the tool's own") {
		t.Errorf("the same claimed call again: error %v, want the id refused as the tool's own", err)
	}
	if len(f.ran) != 1 {
		t.Errorf("run calls %v after a refused repeat, want the one run", f.ran)
	}
}

// A fetch_id the claim did not make, or one for other arguments than it was
// prepared for, is refused and runs nothing; the prepared fetch stays for
// the call it was made for.
func TestBoxFetchRefusesAForgedFetchID(t *testing.T) {
	for _, tc := range []struct {
		name    string
		claim   string // the args the claim is made for; "" makes none
		run     string // "<id>" is the claimed fetch's id
		wantRun bool
		wantErr string
	}{
		{
			name: "an id the claim never made",
			run:  `{"ecosystem":"go","fetch_id":"0123456789abcdef"}`, wantErr: "fetch_id is the tool's own; leave it out",
		},
		{
			name:  "an id with other arguments",
			claim: `{"ecosystem":"go","dir":"/work/app"}`,
			run:   `{"ecosystem":"npm","dir":"/work/app","fetch_id":"<id>"}`, wantErr: "the arguments are not the ones fetch_id was prepared for",
		},
		{
			name:  "an id with the arguments it was prepared for runs",
			claim: `{"ecosystem":"go","dir":"/work/app"}`,
			run:   `{"ecosystem":"go","dir":"/work/app","fetch_id":"<id>"}`, wantRun: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := &fakeFetcher{}
			tl := tool(f, "/work")
			id := "fetch-01"
			var claimed json.RawMessage
			if tc.claim != "" {
				got := claimOf(t, tl, tc.claim)
				id, claimed = fetchIDOf(t, got), got.Rewrite
			}
			_, err := execute(ctx, tl, json.RawMessage(strings.ReplaceAll(tc.run, "<id>", id)))
			switch {
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("error %v, want %q", err, tc.wantErr)
			case tc.wantErr == "" && err != nil:
				t.Errorf("error %v, want none", err)
			}
			if got := len(f.ran) == 1; got != tc.wantRun {
				t.Errorf("run calls %v, want run %t", f.ran, tc.wantRun)
			}
			if tc.claim != "" && !tc.wantRun {
				// The refusal leaves the prepared fetch held for its own call.
				if _, err := execute(ctx, tl, claimed); err != nil || !slices.Equal(f.ran, []string{"fetch-01"}) {
					t.Errorf("the claim's own call after the refusal: run calls %v, error %v", f.ran, err)
				}
			}
		})
	}
}

// fetchIDOf is the id of the fetch a claim's rewrite carries.
func fetchIDOf(t *testing.T, got agenttool.Facts) string {
	t.Helper()
	r, err := decode(got.Rewrite)
	if err != nil {
		t.Fatal(err)
	}
	return r.FetchID
}

// A call the policy allowed with no fetch_id prepares nothing and runs
// nothing. It is refused, and names the failed prepare its claim remembered
// when there is one; a claim that prepared, or no claim, names no failure.
func TestBoxFetchRefusesAnUnclaimedCall(t *testing.T) {
	const call = `{"ecosystem":"go","dir":"/work/app"}`
	const noFetch = "box_fetch: no fetch was prepared for this call, so nothing ran; call box_fetch again"
	for _, tc := range []struct {
		name         string
		claim        string // the args a claim is made for first; "" makes none
		prepErr      error
		wantErr      string
		wantPrepares int
	}{
		{name: "no claim at all", wantErr: noFetch},
		{name: "a claim that prepared, then the call without its id", claim: call, wantErr: noFetch, wantPrepares: 1},
		{name: "a claim that failed for other arguments", claim: `{"ecosystem":"go","dir":"/elsewhere"}`, prepErr: errors.New(noRepo), wantErr: noFetch, wantPrepares: 1},
		{name: "a claim that failed for the same arguments", claim: call, prepErr: errors.New(noRepo), wantErr: "box_fetch: the fetch could not be prepared, so nothing ran: " + noRepo, wantPrepares: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := &fakeFetcher{prepErr: tc.prepErr}
			tl := tool(f, "/work")
			if tc.claim != "" {
				claimOf(t, tl, tc.claim)
			}
			_, err := execute(ctx, tl, json.RawMessage(call))
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("error %v, want %q", err, tc.wantErr)
			}
			if len(f.prepares) != tc.wantPrepares {
				t.Errorf("prepared %d times, want %d: the call without its id prepares nothing", len(f.prepares), tc.wantPrepares)
			}
			if len(f.ran) != 0 || len(f.dropped) != 0 {
				t.Errorf("ran %v, dropped %v; want nothing", f.ran, f.dropped)
			}
		})
	}
}

// A prepare that fails is a tool error with the box host's words, and
// nothing runs.
func TestBoxFetchPrepareErrorIsAToolError(t *testing.T) {
	ctx := context.Background()
	f := &fakeFetcher{prepErr: errors.New(noRepo)}
	tl := tool(f, "/work")
	const call = `{"ecosystem":"go","dir":"/elsewhere"}`
	if got := claimOf(t, tl, call); got.Rewrite != nil {
		t.Errorf("the failed claim rewrites to %s, want none", got.Rewrite)
	}
	_, err := execute(ctx, tl, json.RawMessage(call))
	if want := "box_fetch: the fetch could not be prepared, so nothing ran: " + noRepo; err == nil || err.Error() != want {
		t.Errorf("the error is %v, want %q", err, want)
	}
	if len(f.prepares) != 1 || len(f.ran) != 0 || len(f.dropped) != 0 {
		t.Errorf("prepared %d, ran %v, dropped %v; want the claim's one prepare and nothing run or dropped", len(f.prepares), f.ran, f.dropped)
	}
}

// A prepare that fails once is remembered: every reading of its claim within
// the window says so, with no rewrite, and the call runs nothing, even though
// the box would prepare now.
func TestBoxFetchFailedPrepareIsRememberedAndNeverRuns(t *testing.T) {
	ctx := context.Background()
	f := &fakeFetcher{prepErr: errors.New(noRepo)}
	tl := tool(f, "/work")
	const call = `{"ecosystem":"go","dir":"/elsewhere"}`

	first := claimOf(t, tl, call)
	f.prepErr = nil // the box would prepare now, but the failure is remembered
	second := claimOf(t, tl, call)
	for i, got := range []agenttool.Facts{first, second} {
		if got.Rewrite != nil {
			t.Errorf("reading %d rewrites to %s, want none", i+1, got.Rewrite)
		}
		if len(got.Calls) != 1 || got.Calls[0].Text != "box_fetch cannot be prepared: "+noRepo {
			t.Errorf("reading %d's calls are %+v, want the cannot-be-prepared text", i+1, got.Calls)
		}
	}
	if len(f.prepares) != 1 {
		t.Errorf("prepared %d times, want 1: the second reading reuses the failure", len(f.prepares))
	}

	if _, err := execute(ctx, tl, json.RawMessage(call)); err == nil || err.Error() != "box_fetch: the fetch could not be prepared, so nothing ran: "+noRepo {
		t.Errorf("the call: error %v, want the could-not-be-prepared error", err)
	}
	if len(f.prepares) != 1 || len(f.ran) != 0 {
		t.Errorf("prepared %d, ran %v after the call; want 1 prepare and nothing run", len(f.prepares), f.ran)
	}
}

// The claims held past maxClaims are bounded: the one past the bound drops
// the oldest prepared fetch on the box host, and that fetch can no longer
// run, while the newest still can.
func TestBoxFetchDropsTheOldestPreparedFetch(t *testing.T) {
	ctx := context.Background()
	f := &fakeFetcher{}
	tl := tool(f, "/work")
	var rewrites []json.RawMessage
	for i := 1; i <= maxClaims+1; i++ {
		rewrites = append(rewrites, claimOf(t, tl, fmt.Sprintf(`{"ecosystem":"go","dir":"/work/d%02d"}`, i)).Rewrite)
	}
	if want := []string{"fetch-01"}; !slices.Equal(f.dropped, want) {
		t.Errorf("drop calls %v, want %v", f.dropped, want)
	}
	if _, err := execute(ctx, tl, rewrites[0]); err == nil || !strings.Contains(err.Error(), "fetch_id is the tool's own") {
		t.Errorf("the dropped fetch's call: error %v, want the id refused", err)
	}
	if _, err := execute(ctx, tl, rewrites[maxClaims]); err != nil {
		t.Errorf("the newest fetch's call: %v", err)
	}
	if want := []string{"fetch-17"}; !slices.Equal(f.ran, want) {
		t.Errorf("run calls %v, want %v", f.ran, want)
	}
}

// The directory the prepare gets is the one the call means: the working
// directory by default, a relative dir under it, an absolute dir as
// given, clean as the box host requires.
func TestBoxFetchResolvesTheDirectory(t *testing.T) {
	for _, tc := range []struct {
		name string
		root string
		args string
		want extension.BoxFetch
		err  bool
	}{
		{name: "the working directory by default", root: "/work/app", args: `{"ecosystem":"go"}`, want: extension.BoxFetch{Ecosystem: "go", Dir: "/work/app"}},
		{name: "a dot is the working directory", root: "/work", args: `{"ecosystem":"go","dir":"."}`, want: extension.BoxFetch{Ecosystem: "go", Dir: "/work"}},
		{name: "a relative dir under the working directory", root: "/work", args: `{"ecosystem":"npm","dir":"web/../web/"}`, want: extension.BoxFetch{Ecosystem: "npm", Dir: "/work/web"}},
		{name: "an absolute dir as given, with packages", root: "/work", args: `{"ecosystem":"go","dir":"/work/other","add":["lodash@4"]}`, want: extension.BoxFetch{Ecosystem: "go", Dir: "/work/other", Add: []string{"lodash@4"}}},
		{name: "the ecosystem is trimmed", root: "/work", args: `{"ecosystem":" go "}`, want: extension.BoxFetch{Ecosystem: "go", Dir: "/work"}},
		{name: "no ecosystem is refused", root: "/work", args: `{"dir":"/work"}`, err: true},
		{name: "a blank ecosystem is refused", root: "/work", args: `{"ecosystem":" "}`, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFetcher{}
			tl := tool(f, tc.root)
			_, _, err := agenttool.FactsOf(context.Background(), tl, json.RawMessage(tc.args))
			if (err != nil) != tc.err {
				t.Fatalf("the claim's error %v, want an error %t", err, tc.err)
			}
			if tc.err {
				if len(f.prepares) != 0 {
					t.Errorf("prepared %v for a refused call", f.prepares)
				}
				return
			}
			if len(f.prepares) != 1 {
				t.Fatalf("prepared %d times, want once", len(f.prepares))
			}
			got := f.prepares[0]
			if got.Ecosystem != tc.want.Ecosystem || got.Dir != tc.want.Dir || strings.Join(got.Add, ",") != strings.Join(tc.want.Add, ",") {
				t.Errorf("prepared %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Arguments the schema does not name are refused, whatever their case,
// and so are the wrong types; the schema says so to the model too. A
// fetch_id is refused as the tool's own when no claim made it.
func TestBoxFetchRefusesWhatTheSchemaDoesNot(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
		err  bool
	}{
		{name: "a key the schema does not name", args: `{"ecosystem":"go","version":"1.26"}`, err: true},
		{name: "a key in another case", args: `{"ecosystem":"go","DIR":"/work"}`, err: true},
		{name: "a fetch_id no claim made", args: `{"ecosystem":"go","fetch_id":"0123456789abcdef"}`, err: true},
		{name: "packages as one string", args: `{"ecosystem":"go","add":"lodash"}`, err: true},
		{name: "an empty object", args: `{}`, err: true},
		{name: "no arguments at all", args: ``, err: true},
		{name: "the ecosystem alone", args: `{"ecosystem":"go"}`},
		{name: "every key", args: `{"ecosystem":"go","dir":"/work","add":["lodash@4"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := &fakeFetcher{}
			tl := tool(f, "/work")
			if tc.err {
				// The call as the model wrote it is refused before anything runs.
				if _, err := execute(ctx, tl, json.RawMessage(tc.args)); err == nil {
					t.Errorf("box_fetch %s: no error, want one", tc.args)
				}
				return
			}
			got := claimOf(t, tl, tc.args)
			if _, err := execute(ctx, tl, got.Rewrite); err != nil {
				t.Errorf("box_fetch %s: error %v, want none", tc.args, err)
			}
		})
	}
}

// A download's output is cut to its last 8 KiB, and the cut starts on a
// whole character.
func TestBoxFetchClipsTheOutputToItsEnd(t *testing.T) {
	// 4 KiB of three-byte characters: the last 8 KiB starts one byte into
	// one, so the cut moves on two bytes, to the next character.
	out := strings.Repeat("€", 4<<10)
	want := out[len(out)-(8<<10)+2:]
	if !utf8.ValidString(want) {
		t.Fatal("the expected tail is not valid UTF-8")
	}
	for _, tc := range []struct {
		name   string
		output string
		want   string
	}{
		{name: "short output is whole", output: "npm ERR! 404", want: "npm ERR! 404"},
		{name: "long output keeps its last 8 KiB", output: strings.Repeat("a", 20<<10) + "END", want: strings.Repeat("a", 8<<10-3) + "END"},
		{name: "a cut inside a character starts at the next", output: out, want: want},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFetcher{outcome: extension.BoxFetchOutcome{Failed: "npm install", Exit: 1, Output: tc.output}}
			text, err := runClaimed(t, f, "/work", `{"ecosystem":"go"}`)
			if err != nil {
				t.Fatal(err)
			}
			end, ok := strings.CutPrefix(text, "npm install exited 1; nothing came back and the caches are unchanged.\nOutput (last part):\n")
			if !ok {
				t.Fatalf("the result is %q, want the failure and its output", text)
			}
			if end != tc.want {
				t.Errorf("the output shown is %d bytes, want the %d bytes %q", len(end), len(tc.want), tc.want)
			}
			if !utf8.ValidString(end) {
				t.Errorf("the output shown is not valid UTF-8")
			}
		})
	}
}

// The tool is offered only where the session has a BoxFetcher: in a
// process box, the one tool; otherwise none. It has no rule of its own, so
// the policy asks as it does for any extension's tool; a user's allow rule
// lets it run unasked, and a user's deny turns it off.
func TestBoxFetchKitAndPolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    extension.BoxFetcher
		want int
	}{
		{name: "no box, no tool", f: nil, want: 0},
		{name: "a process box offers the tool", f: &fakeFetcher{}, want: 1},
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
			s := policy.Settings{Builtin: true, Fallback: "ask"}
			if tc.edit != nil {
				tc.edit(&s)
			}
			p, err := policy.Build(s)
			if err != nil {
				t.Fatal(err)
			}
			tl := tool(&fakeFetcher{}, "/work")
			ms, err := factspolicy.Matchers([]agenttool.Tool{tl}, []string{Tool}, nil, nil)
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

// fakeEnv is the Env the Kit option sees in a test: its BoxFetcher, and a
// tool environment whose workspace is rooted at /work. Nothing else is
// called.
type fakeEnv struct {
	extension.Env
	f extension.BoxFetcher
}

func (e fakeEnv) BoxFetcher() extension.BoxFetcher { return e.f }

func (e fakeEnv) ToolEnv() extension.ToolEnv {
	return extension.ToolEnv{Workspace: fakeWorkspace{root: "/work"}}
}

// fakeWorkspace is a workspace whose root is all the Kit option reads.
type fakeWorkspace struct {
	workspace.Workspace
	root string
}

func (w fakeWorkspace) Root() string { return w.root }

// The session reads a call's claim more than once while it decides it: the
// hook whose Rewrite runs, then the policy whose question shows the Text.
// Every reading of the same arguments names the one prepared fetch, so the
// fetch that runs is the one the person was asked about; other arguments,
// or a fetch already run, prepare afresh.
func TestBoxFetchClaimReadTwiceNamesOneFetch(t *testing.T) {
	ctx := context.Background()
	f := &fakeFetcher{}
	tl := tool(f, "/work")
	const call = `{"ecosystem":"go","add":["golang.org/x/sync@v0.25.0"]}`
	hook := claimOf(t, tl, call)
	policy := claimOf(t, tl, call)
	if len(f.prepares) != 1 {
		t.Fatalf("prepares %d, want one for both readings", len(f.prepares))
	}
	if string(hook.Rewrite) != string(policy.Rewrite) {
		t.Errorf("the readings rewrite to %s and %s, want the same fetch", hook.Rewrite, policy.Rewrite)
	}
	if other := claimOf(t, tl, `{"ecosystem":"go","add":["golang.org/x/text@v0.30.0"]}`); string(other.Rewrite) == string(hook.Rewrite) {
		t.Errorf("other arguments took the same fetch: %s", other.Rewrite)
	}
	if _, err := execute(ctx, tl, hook.Rewrite); err != nil {
		t.Fatalf("the claimed call: %v", err)
	}
	if again := claimOf(t, tl, call); string(again.Rewrite) == string(hook.Rewrite) {
		t.Errorf("a claim after the run took the fetch that ran: %s", again.Rewrite)
	}
	if len(f.prepares) != 3 {
		t.Errorf("prepares %d, want 3 (the call, the other arguments, the call after its run)", len(f.prepares))
	}
}

// A prepared fetch older than reuseWithin is not taken again: a claim on the
// same arguments then snapshots the manifests afresh.
func TestBoxFetchRecentIsBoundedInTime(t *testing.T) {
	s := &fetches{ids: map[string]claimed{}}
	a := args{Ecosystem: "go", Dir: "/work"}
	now := time.Now()
	s.ids["old"] = claimed{prepared: extension.BoxFetchPrepared{ID: "old"}, args: a, seq: 1, at: now.Add(-reuseWithin)}
	if _, ok := s.recent(a, "", now); ok {
		t.Errorf("a fetch prepared reuseWithin ago was taken again")
	}
	s.ids["new"] = claimed{prepared: extension.BoxFetchPrepared{ID: "new"}, args: a, seq: 2, at: now.Add(-time.Second)}
	if c, ok := s.recent(a, "", now); !ok || c.prepared.ID != "new" {
		t.Errorf("recent = %q, %t; want the fetch prepared a second ago", c.prepared.ID, ok)
	}
}

// A failed prepare is remembered for the window like a fetch: one from
// reuseWithin ago is not taken again, and one from a second ago is, with its
// error.
func TestBoxFetchRememberedFailureIsBoundedInTime(t *testing.T) {
	s := &fetches{ids: map[string]claimed{}}
	a := args{Ecosystem: "go", Dir: "/work"}
	now := time.Now()
	s.addFailure(a, "", errors.New("old"), now.Add(-reuseWithin))
	if _, ok := s.recent(a, "", now); ok {
		t.Errorf("a failure from reuseWithin ago was taken again")
	}
	s.addFailure(a, "", errors.New("new"), now.Add(-time.Second))
	if c, ok := s.recent(a, "", now); !ok || c.err == nil || c.err.Error() != "new" {
		t.Errorf("recent = %+v, %t; want the failure of a second ago", c, ok)
	}
}

// A reading marked with the call the session decides takes the claim made
// for that call however long ago, so a slow hook between the policy's
// reading and the rewrite's cannot show the person one fetch and run
// another; a reading for another call, or one that names no call, does not
// take it.
func TestBoxFetchRecentIsTheDecidedCalls(t *testing.T) {
	s := &fetches{ids: map[string]claimed{}}
	a := args{Ecosystem: "go", Dir: "/work"}
	now := time.Now()
	s.ids["mine"] = claimed{prepared: extension.BoxFetchPrepared{ID: "mine"}, args: a, seq: 1, at: now.Add(-time.Hour), call: "run\x00c1"}
	tests := []struct {
		name string
		call string
		want string
	}{
		{"the same call an hour later", "run\x00c1", "mine"},
		{"another call", "run\x00c2", ""},
		{"no call", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, ok := s.recent(a, tt.call, now)
			if got := c.prepared.ID; ok != (tt.want != "") || got != tt.want {
				t.Errorf("recent = %q, %t; want %q", got, ok, tt.want)
			}
		})
	}
}

// Two readings of one decided call name one prepared fetch; a reading for
// the next call, for a call of a later turn with the same id (some servers
// number calls per response), and one that names no call, prepare afresh.
func TestBoxFetchClaimFollowsTheDecidedCall(t *testing.T) {
	f := &fakeFetcher{}
	tl := tool(f, "/work")
	call := `{"ecosystem":"go","add":["golang.org/x/sync@v0.25.0"]}`
	read := func(ctx context.Context) string {
		t.Helper()
		got, _, err := agenttool.FactsOf(ctx, tl, json.RawMessage(call))
		if err != nil {
			t.Fatalf("the claim: %v", err)
		}
		return string(got.Rewrite)
	}
	c1 := extension.WithDecidingCall(context.Background(), "run", 1, "c1")
	policy, hook := read(c1), read(c1)
	if policy != hook || len(f.prepares) != 1 {
		t.Fatalf("one call's readings rewrite to %s and %s after %d prepares, want one fetch", policy, hook, len(f.prepares))
	}
	if next := read(extension.WithDecidingCall(context.Background(), "run", 1, "c2")); next == policy {
		t.Errorf("the next call took the fetch prepared for c1: %s", next)
	}
	if later := read(extension.WithDecidingCall(context.Background(), "run", 2, "c1")); later == policy {
		t.Errorf("a later turn's call with the same id took the fetch prepared for c1: %s", later)
	}
	if unmarked := read(context.Background()); unmarked == policy {
		t.Errorf("a reading that names no call took the fetch prepared for c1: %s", unmarked)
	}
	if len(f.prepares) != 4 {
		t.Errorf("prepares %d, want 4", len(f.prepares))
	}
}
