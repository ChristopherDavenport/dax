package agent

// The folder's pass (passes.go): "yes, for this folder, this session" to
// dax-coding's ask for a file named like a secret.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

const cfgWords = `reading files named "secret" in app/cfg/ and the folders under it`

// passOptions is a session over files that ask for their names, in a folder and
// beside it.
func passOptions(t *testing.T, model openresponses.Streamer) Options {
	t.Helper()
	o := options(t, model)
	o.Policy = confirmPolicy(t)
	for _, f := range []string{
		"app/cfg/a-secret.txt", "app/cfg/b-secret.txt", "app/cfg/u-secret.txt", "app/cfg/sub/c-secret.json", "app/cfg/.env",
		"app/d-secret.txt", "app/cfg2/e-secret.txt", "f-secret.txt", "secrets/db.txt", "secrets/id_rsa",
	} {
		write(t, filepath.Join(o.Dir, filepath.FromSlash(f)), "x\n")
	}
	return o
}

func readCall(path string) [2]string {
	return [2]string{"read", fmt.Sprintf(`{"path":%q}`, path)}
}

// passAsks drives the prompt, granting each pass offered when grant, refusing
// what else is asked: the arguments asked about and the words offered with each.
func passAsks(t *testing.T, s *Session, grant bool, prompt string) (asked, offered []string) {
	t.Helper()
	ctx := context.Background()
	_, err := Drive(ctx, s, Rules{Permit: func(c *openresponses.FunctionCall, _ string) PermitAnswer {
		o := s.GrantOffer(ctx, c.CallID)
		asked, offered = append(asked, c.Name+" "+c.Arguments), append(offered, o.Words)
		if !grant || o.Words == "" {
			return PermitAnswer{Allow: false}
		}
		if o.Saved {
			t.Errorf("a pass offered to be kept for the project: %+v", o)
		}
		return PermitAnswer{Allow: true, Grant: GrantSession, Rule: o.Rule}
	}}, openresponses.UserText(prompt))
	if err != nil {
		t.Fatal(err)
	}
	return asked, offered
}

// A pass lets through the reads under its folder that ask for a name alone, in
// this session: not a file another rule asks about, a write, or anything
// beside the folder.
func TestAFolderPassCoversItsFolderAlone(t *testing.T) {
	t.Parallel()
	covered := [][2]string{
		readCall("app/cfg/b-secret.txt"),
		readCall("app/cfg/sub/c-secret.json"),
		{"grep", `{"pattern":"x","path":"app/cfg/b-secret.txt"}`},
		{"ls", `{"path":"app/cfg/b-secret.txt"}`},
		bashCall("cat app/cfg/b-secret.txt"),
		bashCall("cat app/cfg/a-secret.txt app/cfg/b-secret.txt"),
	}
	beside := [][2]string{
		// No rule allows a redirect's line, whatever the file is named.
		bashCall("cat < app/cfg/b-secret.txt"),
		readCall("app/cfg/.env"),
		{"write", `{"path":"app/cfg/a-secret.txt","content":"y"}`},
		{"edit", `{"path":"app/cfg/a-secret.txt","old_string":"x","new_string":"y"}`},
		bashCall("echo y > app/cfg/a-secret.txt"),
		readCall("app/d-secret.txt"),
		readCall("app/cfg/../d-secret.txt"),
		readCall("app/cfg2/e-secret.txt"),
		readCall("f-secret.txt"),
		bashCall("cat app/cfg/a-secret.txt app/d-secret.txt"),
		bashCall("cat app/cfg/a-secret.txt app/cfg/.env"),
	}
	model := perPrompt{"first": {readCall("app/cfg/a-secret.txt")}, "covered": covered, "beside": beside}
	o := passOptions(t, model)
	s := newSession(t, o)
	if _, offered := passAsks(t, s, true, "first"); !slices.Equal(offered, []string{cfgWords}) {
		t.Fatalf("offered %q, want %q", offered, cfgWords)
	}
	if asked, _ := passAsks(t, s, false, "covered"); len(asked) != 0 {
		t.Errorf("asked about what the folder's pass covers: %q", asked)
	}
	if asked, _ := passAsks(t, s, false, "beside"); len(asked) != len(beside) {
		t.Errorf("asked %d of %d calls the pass does not cover: %q", len(asked), len(beside), asked)
	}

	// It ends with the session.
	again := newSession(t, o)
	if asked, _ := passAsks(t, again, false, "covered"); len(asked) != len(covered) {
		t.Errorf("a new session asked %d of %d: %q", len(asked), len(covered), asked)
	}
}

// peeker is another extension whose tool claims a read of path, and is held to
// the rules of reads, with the ask rules given of its own.
func peeker(path string, asks ...string) extension.Extension {
	return extension.Extension{
		Name: "peeker",
		Tools: func(extension.ToolEnv) []agenttool.Tool {
			args, _ := json.Marshal(map[string]string{"path": path})
			return []agenttool.Tool{agenttool.NewFunc("peek", "Looks.", json.RawMessage(`{"type":"object"}`),
				func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Text("seen"), nil },
				agenttool.WithFacts(func(context.Context, json.RawMessage) (agenttool.Facts, error) {
					return agenttool.Facts{Calls: []agenttool.FactCall{{Tool: "read", Args: args, Text: "read " + path}}}, nil
				}))}
		},
		HeldTo: map[string][]string{"peek": {"read"}},
		Policy: policy.Rules{Allow: []string{"peek"}, Ask: asks},
	}
}

// A pass is offered only where the name is all that asks.
func TestWhereAFolderPassIsOffered(t *testing.T) {
	t.Parallel()
	inCfg := readCall("app/cfg/a-secret.txt")
	for _, c := range []struct {
		name string
		call [2]string
		edit func(*Options)
		want string
	}{
		{name: "a file", call: inCfg, want: cfgWords},
		{name: "a line of shell", call: bashCall("cat app/cfg/a-secret.txt app/cfg/b-secret.txt"), want: cfgWords},
		{name: "a folder of secrets", call: readCall("secrets/db.txt"), want: "reading files in secrets/ and the folders under it"},
		{name: "the folder itself", call: [2]string{"ls", `{"path":"secrets"}`}, want: "reading files in secrets/ and the folders under it"},
		{name: "a file that is not there", call: readCall("app/cfg/zz-secret")},
		{name: "one named to reach further up", call: readCall("app/zz-secret")},
		{name: "a key in it", call: readCall("secrets/id_rsa")},
		{name: "a .env", call: readCall("app/cfg/.env")},
		{name: "at the root", call: readCall("f-secret.txt")},
		{name: "two folders", call: bashCall("cat app/cfg/a-secret.txt app/d-secret.txt")},
		{name: "a write beside it", call: bashCall("cat app/cfg/a-secret.txt && touch z")},
		{name: "a write", call: [2]string{"write", `{"path":"app/cfg/a-secret.txt","content":"y"}`}},
		{name: "the user's ask", call: inCfg, edit: func(o *Options) { o.Policy.User.Ask = []string{"Read(app/cfg/*)"} }},
		{name: "the project's ask", call: inCfg, edit: func(o *Options) { o.Policy.Project.Ask = []string{"Read(app/cfg/*)"} }},
		{name: "another extension's tool", call: [2]string{"peek", `{}`}, want: cfgWords,
			edit: func(o *Options) { o.Extensions = append(o.Extensions, peeker("app/cfg/a-secret.txt")) }},
		{name: "another extension's ask", call: [2]string{"peek", `{}`},
			edit: func(o *Options) { o.Extensions = append(o.Extensions, peeker("app/cfg/a-secret.txt", "peek")) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			o := passOptions(t, &scripted{calls: [][2]string{c.call}})
			if c.edit != nil {
				c.edit(&o)
			}
			s := newSession(t, o)
			if asked, offered := passAsks(t, s, false, "go"); !slices.Equal(offered, []string{c.want}) {
				t.Errorf("asked %q, offered %q, want %q", asked, offered, c.want)
			}
		})
	}
}

// Every other rule goes on asking under a folder passed: the user's and the
// project's, which the pass's set repeats.
func TestOtherAsksStandUnderAFolderPass(t *testing.T) {
	t.Parallel()
	model := perPrompt{
		"first": {readCall("app/cfg/a-secret.txt")},
		"then":  {readCall("app/cfg/b-secret.txt"), readCall("app/cfg/u-secret.txt"), readCall("app/cfg/sub/c-secret.json")},
	}
	o := passOptions(t, model)
	o.Policy.Project.Ask = []string{"Read(app/cfg/b*)"}
	o.Policy.User.Ask = []string{"Read(app/cfg/u*)"}
	s := newSession(t, o)
	passAsks(t, s, true, "first")
	asked, _ := passAsks(t, s, false, "then")
	if len(asked) != 2 || !strings.Contains(asked[0], "b-secret") || !strings.Contains(asked[1], "u-secret") {
		t.Errorf("asked %q, want the project's ask and the user's", asked)
	}
}

// The pass's copy of the other asks is made anew with the policy: a mode with
// no asks asks none, and the project's are back after it. (Plan mode refuses
// what would ask, so nothing is asked there.)
func TestAFolderPassFollowsTheMode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := perPrompt{
		"first": {readCall("app/cfg/a-secret.txt")},
		"b":     {readCall("app/cfg/b-secret.txt")},
		"u":     {readCall("app/cfg/u-secret.txt")},
	}
	o := passOptions(t, model)
	o.Policy.Project.Ask = []string{"Read(app/cfg/b*)"}
	s := newSession(t, o)
	passAsks(t, s, true, "first")
	for _, step := range []struct {
		mode string
		b    int
	}{{policy.ModeBypass, 0}, {policy.ModeDefault, 1}, {policy.ModeAcceptEdits, 1}} {
		if _, err := s.SetMode(ctx, step.mode); err != nil {
			t.Fatal(err)
		}
		if asked, _ := passAsks(t, s, false, "b"); len(asked) != step.b {
			t.Errorf("%s: the project's ask asked %q, want %d", step.mode, asked, step.b)
		}
		if asked, _ := passAsks(t, s, false, "u"); len(asked) != 0 {
			t.Errorf("%s: asked about the folder passed: %q", step.mode, asked)
		}
	}
}

// A resumed session has the passes it had, and a revoked one stays revoked.
func TestAFolderPassComesBackOnResume(t *testing.T) {
	t.Parallel()
	for _, revoked := range []bool{false, true} {
		t.Run(fmt.Sprint("revoked ", revoked), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			model := perPrompt{"first": {readCall("app/cfg/a-secret.txt")}, "b": {readCall("app/cfg/b-secret.txt")}, "beside": {readCall("app/d-secret.txt")}}
			o := passOptions(t, model)
			s := newSession(t, o)
			passAsks(t, s, true, "first")
			if revoked {
				s.Kit.Engine().Revoke(agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)), policy.SourcePass)
			}
			id := s.ID()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			r, err := Resume(ctx, o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			want := 0
			if revoked {
				want = 1
			}
			if asked, _ := passAsks(t, r, false, "b"); len(asked) != want {
				t.Errorf("the resumed session asked %q, want %d", asked, want)
			}
			if asked, _ := passAsks(t, r, false, "beside"); len(asked) != 1 {
				t.Errorf("beside the folder it asked %q, want once", asked)
			}
		})
	}
}

// A pass granted to the conversation decides a sub-agent's calls under the
// sub-agent's scope, and nothing of a caller's from outside, whose question is
// offered none.
func TestWhatASubagentHasOfAFolderPass(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := passOptions(t, &scripted{})
	o.Policy.Project.Ask = []string{"Read(app/cfg/b*)"}
	s, decide := childOf(t, o)
	child := agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)+"/child")
	// A caller's sub-agent is under the caller's own conversation.
	caller := context.WithValue(agentpolicy.ContextWithGrantScope(ctx, "theirs/child"), peerKey{}, "A2A caller alice")
	offered := func(id string, c [2]string) GrantOffer {
		return s.QuestionOffer(ctx, agentturn.Question{Call: &agentturn.AskedCall{CallID: id, Name: c[0], Args: json.RawMessage(c[1])}})
	}
	first := readCall("app/cfg/a-secret.txt")
	if d := decide(caller, first)[0]; d.Action != agentturn.Defer {
		t.Fatalf("a caller's sub-agent: %v", d.Action)
	}
	if got := offered("c1-0", first); got != (GrantOffer{}) {
		t.Errorf("a caller's question is offered %+v", got)
	}
	if d := decide(child, first)[0]; d.Action != agentturn.Defer {
		t.Fatalf("before any pass: %v", d.Action)
	}
	got := offered("c2-0", first)
	if got.Words != cfgWords || got.Saved {
		t.Fatalf("offered %+v", got)
	}
	// The question's own call, and no other of its ID.
	if other := offered("c2-0", readCall("app/d-secret.txt")); other != (GrantOffer{}) {
		t.Errorf("another call of the same ID is offered %+v", other)
	}
	if err := s.GrantQuestion(ctx, agentturn.Question{Call: &agentturn.AskedCall{CallID: "c2-0", Name: first[0], Args: json.RawMessage(first[1])}}, got.Rule); err != nil {
		t.Fatal(err)
	}
	later := agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)+"/later")
	for _, c := range []struct {
		name string
		ctx  context.Context
		call [2]string
		want agentturn.ToolAction
	}{
		{"the sub-agent that asked", child, readCall("app/cfg/sub/c-secret.json"), agentturn.Allow},
		{"one made later", later, readCall("app/cfg/a-secret.txt"), agentturn.Allow},
		{"its shell", later, bashCall("cat app/cfg/a-secret.txt"), agentturn.Allow},
		{"a .env there", child, readCall("app/cfg/.env"), agentturn.Defer},
		{"a write there", child, [2]string{"write", `{"path":"app/cfg/a-secret.txt","content":"y"}`}, agentturn.Defer},
		{"beside it", child, readCall("app/d-secret.txt"), agentturn.Defer},
		{"the project's ask", later, readCall("app/cfg/b-secret.txt"), agentturn.Defer},
		{"a caller's", caller, readCall("app/cfg/a-secret.txt"), agentturn.Defer},
	} {
		if d := decide(c.ctx, c.call)[0]; d.Action != c.want {
			t.Errorf("%s: %v (%s), want %v", c.name, d.Action, d.Reason, c.want)
		}
	}
}

// A made agent's call that only a folder's pass allows is the person's yes,
// as one a session grant allows is: its tasks' events may start runs. Where a
// shipped rule allows the read as well, the pass adds no consent to it.
func TestAFolderPassIsThePersonsYes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		builtin bool
		want    string
	}{
		{"only the pass allows it", false, agenttool.ConsentRule(policy.SourcePass)},
		{"a shipped rule allows it too", true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			o := passOptions(t, &scripted{})
			o.Policy.Builtin = c.builtin
			s, decide := childOf(t, o)
			child := agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)+"/child")
			first := readCall("app/cfg/a-secret.txt")
			decide(child, first)
			consent := func(id string) string {
				return s.childConsent(ctx, agentturn.ConsentCall{CallID: id, Tool: "read"})
			}
			if got := consent("c1-0"); got != "" {
				t.Fatalf("a call that asks has consent %q", got)
			}
			q := agentturn.Question{Call: &agentturn.AskedCall{CallID: "c1-0", Name: first[0], Args: json.RawMessage(first[1])}}
			if err := s.GrantQuestion(ctx, q, s.QuestionOffer(ctx, q).Rule); err != nil {
				t.Fatal(err)
			}
			if d := decide(child, readCall("app/cfg/b-secret.txt"))[0]; d.Action != agentturn.Allow {
				t.Fatalf("after the pass: %v (%s)", d.Action, d.Reason)
			}
			if got := consent("c2-0"); got != c.want {
				t.Errorf("consent %q, want %q", got, c.want)
			}
		})
	}
}

// A sub-agent's copy of the other asks is made anew with the mode, as the
// conversation's is.
func TestASubagentsFolderPassFollowsTheMode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := passOptions(t, &scripted{})
	o.Policy.Project.Ask = []string{"Read(app/cfg/b*)"}
	s, decide := childOf(t, o)
	child := agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)+"/child")
	first := readCall("app/cfg/a-secret.txt")
	decide(child, first)
	q := agentturn.Question{Call: &agentturn.AskedCall{CallID: "c1-0", Name: first[0], Args: json.RawMessage(first[1])}}
	if err := s.GrantQuestion(ctx, q, s.QuestionOffer(ctx, q).Rule); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		mode string
		b    agentturn.ToolAction
	}{{policy.ModeDefault, agentturn.Defer}, {policy.ModeBypass, agentturn.Allow}, {policy.ModeDefault, agentturn.Defer}, {policy.ModeAcceptEdits, agentturn.Defer}} {
		if _, err := s.SetMode(ctx, step.mode); err != nil {
			t.Fatal(err)
		}
		if d := decide(child, readCall("app/cfg/b-secret.txt"))[0]; d.Action != step.b {
			t.Errorf("%s: the project's ask: %v (%s), want %v", step.mode, d.Action, d.Reason, step.b)
		}
		if d := decide(child, first)[0]; d.Action != agentturn.Allow {
			t.Errorf("%s: the folder passed: %v (%s)", step.mode, d.Action, d.Reason)
		}
	}
}

// A pass holds as the saved grants make the policy anew: one kept after it,
// and one of a server that joins later. The other asks stand, for the
// conversation and for a sub-agent.
func TestAFolderPassHoldsAsSavedGrantsCome(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	command := testServer()
	ping := [2]string{"mcp__p__ping", `{}`}
	model := perPrompt{
		"ping":    {ping},
		"first":   {readCall("app/cfg/a-secret.txt")},
		"keep":    {bashCall("touch x")},
		"covered": {readCall("app/cfg/a-secret.txt"), readCall("app/cfg/sub/c-secret.json")},
		"asks":    {readCall("app/cfg/b-secret.txt"), readCall("app/cfg/u-secret.txt")},
	}
	o := passOptions(t, model)
	o.Policy.Project.Ask = []string{"Read(app/cfg/b*)"}
	o.Policy.User.Ask = []string{"Read(app/cfg/u*)"}
	keep := func(s *Session, prompt string) {
		t.Helper()
		var asked, offered []string
		if _, err := Drive(ctx, s, grantPermit(s, GrantSaved, &asked, &offered), openresponses.UserText(prompt)); err != nil {
			t.Fatal(err)
		}
		if len(asked) != 1 {
			t.Fatalf("%s asked %q", prompt, asked)
		}
	}
	// A grant of the server's tool is kept for the project, to come with it.
	before := newSession(t, o)
	if _, err := before.AddMCP(ctx, "p", command); err != nil {
		t.Fatal(err)
	}
	keep(before, "ping")
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}

	s, decide := childOf(t, o)
	child := agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)+"/child")
	passAsks(t, s, true, "first")
	holds := func(when string) {
		t.Helper()
		if asked, _ := passAsks(t, s, false, "covered"); len(asked) != 0 {
			t.Errorf("%s: asked about the folder passed: %q", when, asked)
		}
		if asked, _ := passAsks(t, s, false, "asks"); len(asked) != 2 {
			t.Errorf("%s: the project's ask and the user's asked %q", when, asked)
		}
		if d := decide(child, readCall("app/cfg/a-secret.txt"))[0]; d.Action != agentturn.Allow {
			t.Errorf("%s: a sub-agent in the folder: %v (%s)", when, d.Action, d.Reason)
		}
		if d := decide(child, readCall("app/cfg/b-secret.txt"))[0]; d.Action != agentturn.Defer {
			t.Errorf("%s: a sub-agent and the project's ask: %v", when, d.Action)
		}
	}
	holds("after the pass")
	keep(s, "keep")
	holds("after a grant kept")
	if _, err := s.AddMCP(ctx, "p", command); err != nil {
		t.Fatal(err)
	}
	// Its kept grant came with it.
	if asked, _ := passAsks(t, s, false, "ping"); len(asked) != 0 {
		t.Errorf("the server's kept grant: asked %q", asked)
	}
	holds("after a server joined")
}

// A resumed session takes from its record only what a pass would give: the
// record is a file, and whatever wrote it could put any rule there.
func TestAResumeTakesOnlyPassesFromItsRecord(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := perPrompt{
		"first": {readCall("app/cfg/a-secret.txt")},
		"b":     {readCall("app/cfg/b-secret.txt")},
		"others": {
			bashCall("rm f-secret.txt"), readCall("app/cfg/.env"), readCall("app/d-secret.txt"),
		},
	}
	o := passOptions(t, model)
	s := newSession(t, o)
	passAsks(t, s, true, "first")
	s.grants.mu.Lock()
	err := s.activatePasses(ctx, s.Kit.GrantScope(ctx), append(slices.Clone(s.grants.passed),
		"bash(rm:*)", "read(app/cfg/.env)", "read(app/d-secret.txt)"))
	s.grants.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if asked, _ := passAsks(t, r, false, "b"); len(asked) != 0 {
		t.Errorf("the pass did not come back: asked %q", asked)
	}
	if asked, _ := passAsks(t, r, false, "others"); len(asked) != 3 {
		t.Errorf("asked %q, want all three: no pass gave them", asked)
	}
}
