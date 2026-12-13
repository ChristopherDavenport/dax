package boxfetch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// prepared is the fetch every fake prepares: go packages for the project
// at /work/app, with the question the box host would write.
var prepared = extension.BoxFetchPrepared{
	ID: "0123456789abcdef", Question: "Fetch go packages for /work/app?",
	Ecosystem: "go", Repo: "/work", Dir: "app",
}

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
	return prepared, nil
}

func (f *fakeFetcher) RunFetch(_ context.Context, id string) (extension.BoxFetchOutcome, error) {
	f.ran = append(f.ran, id)
	return f.outcome, f.runErr
}

func (f *fakeFetcher) DropFetch(_ context.Context, id string) error {
	f.dropped = append(f.dropped, id)
	return f.dropErr
}

// fakeAsk is the elicitor on a call's context: it answers ans, or fails
// with err, and records each question put to it.
type fakeAsk struct {
	ans   agenttool.Answer
	err   error
	asked []agenttool.Elicitation
}

func (a *fakeAsk) elicit(_ context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
	a.asked = append(a.asked, q)
	return a.ans, a.err
}

// run calls box_fetch with args over f, in a box whose working directory
// is root, on ctx.
func run(ctx context.Context, f extension.BoxFetcher, root, args string) (string, error) {
	res, err := tool(f, root).Execute(ctx, agenttool.Call{Args: json.RawMessage(args)})
	return res.Output.String(), err
}

// The person's answer decides the fetch: a yes runs it and brings back
// what it wrote; a no, a cancel and a question nobody could answer drop
// it and run nothing; a run that fails is an error.
func TestBoxFetchAnswers(t *testing.T) {
	const args = `{"ecosystem":"go","dir":"/work/app","add":["golang.org/x/sync@v0.25.0"]}`
	for _, tc := range []struct {
		name      string
		ans       *agenttool.Answer // nil: no elicitor on the context
		elicitErr error
		fetch     fakeFetcher
		wantRun   bool
		wantDrop  bool
		wantAsked bool
		wantErr   bool
		want      []string // in the result
	}{
		{
			name: "a yes runs the fetch and reports what came back",
			ans:  &agenttool.Answer{Action: agenttool.ActionAccept},
			fetch: fakeFetcher{outcome: extension.BoxFetchOutcome{
				Ran: 2, Brought: []extension.BoxFetchedFile{{Path: "go.mod", How: "fields require"}, {Path: "go.sum", How: "new"}},
				Copied: 3, Kept: 1, Replaced: 0,
			}},
			wantRun: true, wantAsked: true,
			want: []string{
				"Fetched go for /work/app: 2 command(s) ran.",
				"Brought back: go.mod (fields require), go.sum (new).",
				"Caches: 3 new, 1 kept, 0 replaced.",
				"Now run the offline step in the box.",
			},
		},
		{
			name:      "a yes that brings nothing back says so",
			ans:       &agenttool.Answer{Action: agenttool.ActionAccept},
			fetch:     fakeFetcher{outcome: extension.BoxFetchOutcome{Ran: 1, Kept: 4}},
			wantRun:   true,
			wantAsked: true,
			want:      []string{"No manifest changed.", "Caches: 0 new, 4 kept, 0 replaced."},
		},
		{
			name: "a failed command brings nothing back and shows the end of its output",
			ans:  &agenttool.Answer{Action: agenttool.ActionAccept},
			fetch: fakeFetcher{outcome: extension.BoxFetchOutcome{
				Failed: "npm install", Exit: 1, Output: "npm ERR! 404 lodash",
			}},
			wantRun: true, wantAsked: true,
			want: []string{
				"npm install exited 1; nothing came back and the caches are unchanged.",
				"Output (last part):\nnpm ERR! 404 lodash",
			},
		},
		{
			name:      "a no drops the fetch and runs nothing",
			ans:       &agenttool.Answer{Action: agenttool.ActionDecline, Note: "not that version"},
			wantDrop:  true,
			wantAsked: true,
			want:      []string{"The person refused the fetch, so nothing ran.", `The person said: "not that version".`},
		},
		{
			name:      "a no whose drop fails still says so, and runs nothing",
			ans:       &agenttool.Answer{Action: agenttool.ActionDecline},
			fetch:     fakeFetcher{dropErr: errors.New("box: fetch 0123456789abcdef: busy")},
			wantDrop:  true,
			wantAsked: true,
			want:      []string{"The person refused the fetch, so nothing ran.", "could not be dropped: box: fetch 0123456789abcdef: busy"},
		},
		{
			name:      "a cancel is nobody answering, and runs nothing",
			ans:       &agenttool.Answer{Action: agenttool.ActionCancel},
			wantDrop:  true,
			wantAsked: true,
			want:      []string{"Nobody could answer the question, so nothing ran."},
		},
		{
			name:      "a question that failed is nobody answering",
			ans:       &agenttool.Answer{Action: agenttool.ActionAccept},
			elicitErr: errors.New("no front"),
			wantDrop:  true,
			wantAsked: true,
			want:      []string{"Nobody could answer the question, so nothing ran."},
		},
		{
			name:     "no elicitor is nobody answering",
			wantDrop: true,
			want:     []string{"Nobody could answer the question, so nothing ran."},
		},
		{
			name:    "a run the box host cannot finish is an error",
			ans:     &agenttool.Answer{Action: agenttool.ActionAccept},
			fetch:   fakeFetcher{runErr: errors.New("box: the box host closed without answering the fetch.run request")},
			wantRun: true, wantAsked: true, wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.fetch
			ctx := context.Background()
			var ask *fakeAsk
			if tc.ans != nil {
				ask = &fakeAsk{ans: *tc.ans, err: tc.elicitErr}
				ctx = agenttool.ContextWithElicitor(ctx, ask.elicit)
			}
			text, err := run(ctx, &f, "/work", args)
			if (err != nil) != tc.wantErr {
				t.Fatalf("box_fetch error %v, want an error %t", err, tc.wantErr)
			}
			if got := len(f.ran) == 1; got != tc.wantRun || (tc.wantRun && f.ran[0] != prepared.ID) {
				t.Errorf("run calls %v, want run %t of %s", f.ran, tc.wantRun, prepared.ID)
			}
			if got := len(f.dropped) == 1; got != tc.wantDrop || (tc.wantDrop && f.dropped[0] != prepared.ID) {
				t.Errorf("drop calls %v, want drop %t of %s", f.dropped, tc.wantDrop, prepared.ID)
			}
			if ask != nil && len(ask.asked) != 1 || ask == nil && tc.wantAsked {
				t.Fatalf("asked %d times, want one question with an elicitor", len(ask.asked))
			}
			if ask != nil {
				if q := ask.asked[0]; q.Message != prepared.Question || q.Schema != nil || q.URL != "" {
					t.Errorf("the question is %+v, want the prepared question with no form", q)
				}
			}
			if tc.wantErr {
				return
			}
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("the result is %q, want it to contain %q", text, w)
				}
			}
		})
	}
}

// A call that cannot be prepared is a tool error with the box host's
// words, and nothing is asked or run.
func TestBoxFetchPrepareErrorIsAToolError(t *testing.T) {
	f := &fakeFetcher{prepErr: errors.New("box dax-app: dir /elsewhere is in no repository the box cloned")}
	ask := &fakeAsk{ans: agenttool.Answer{Action: agenttool.ActionAccept}}
	_, err := run(agenttool.ContextWithElicitor(context.Background(), ask.elicit), f, "/work", `{"ecosystem":"go","dir":"/elsewhere"}`)
	if err == nil || !strings.Contains(err.Error(), "no repository the box cloned") {
		t.Errorf("the error is %v, want the box host's", err)
	}
	if len(ask.asked) != 0 || len(f.ran) != 0 || len(f.dropped) != 0 {
		t.Errorf("asked %d, ran %v, dropped %v; want nothing", len(ask.asked), f.ran, f.dropped)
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
			_, err := run(context.Background(), f, tc.root, tc.args)
			if (err != nil) != tc.err {
				t.Fatalf("box_fetch error %v, want an error %t", err, tc.err)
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
// and so are the wrong types; the schema says so to the model too.
func TestBoxFetchRefusesWhatTheSchemaDoesNot(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
		err  bool
	}{
		{name: "a key the schema does not name", args: `{"ecosystem":"go","version":"1.26"}`, err: true},
		{name: "a key in another case", args: `{"ecosystem":"go","DIR":"/work"}`, err: true},
		{name: "packages as one string", args: `{"ecosystem":"go","add":"lodash"}`, err: true},
		{name: "an empty object", args: `{}`, err: true},
		{name: "no arguments at all", args: ``, err: true},
		{name: "the ecosystem alone", args: `{"ecosystem":"go"}`},
		{name: "every key", args: `{"ecosystem":"go","dir":"/work","add":["lodash@4"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := run(context.Background(), &fakeFetcher{}, "/work", tc.args)
			if (err != nil) != tc.err {
				t.Errorf("box_fetch %s: error %v, want an error %t", tc.args, err, tc.err)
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
			ask := &fakeAsk{ans: agenttool.Answer{Action: agenttool.ActionAccept}}
			text, err := run(agenttool.ContextWithElicitor(context.Background(), ask.elicit), f, "/work", `{"ecosystem":"go"}`)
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
// process box, the one tool; otherwise none. Its shipped rule allows it
// and nothing else, a user's deny turns it off, and "builtin": false
// drops the allow, so the person is asked.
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
	shipped := policy.Shipped{Name: e.Name, Rules: e.Policy, Owns: e.Owns}
	for _, tc := range []struct {
		name string
		edit func(*policy.Settings)
		want agentturn.ToolAction
	}{
		{"shipped", nil, agentturn.Allow},
		{"builtin off", func(s *policy.Settings) { s.Builtin = false }, agentturn.Defer},
		{"the user's deny", func(s *policy.Settings) { s.User.Deny = []string{Tool} }, agentturn.Block},
		{"the project's ask", func(s *policy.Settings) { s.Project.Ask = []string{Tool} }, agentturn.Defer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := policy.Settings{Builtin: true, Fallback: "ask", Shipped: []policy.Shipped{shipped}}
			if tc.edit != nil {
				tc.edit(&s)
			}
			p, err := policy.Build(s)
			if err != nil {
				t.Fatal(err)
			}
			eng, err := agentpolicy.Build(p, nil)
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
