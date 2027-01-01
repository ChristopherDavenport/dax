package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/policy"
)

// coverServers are the servers the tables of this file have under each name.
func coverServers() map[string]*grantServer {
	return map[string]*grantServer{
		"mine":    {Origin: originUser, Name: "mine"},
		"theirs":  {Origin: originProject, Name: "theirs", Declaration: "d"},
		"offered": {Origin: originOffered, Name: "offered", Address: "a"},
		"unit":    {Origin: originBox, Name: "unit"},
		"made":    {Origin: originWorkspace, Name: "made", Place: "p"},
		"unnamed": nil,
	}
}

// coverCases is what a grant of each rule covers: whose tools it names, and
// whether a session with a grants file can keep it for the project.
var coverCases = []struct {
	rule  string
	state serverState
	// server is the name of coverServers it is bound to, "" for none.
	server string
	keep   bool
}{
	{rule: "bash(echo hi)", state: ruleOfNoServer, keep: true},
	{rule: "write", state: ruleOfNoServer, keep: true},
	{rule: "mcp__mine__ping", state: serverIdentified, server: "mine", keep: true},
	{rule: "mcp__mine__*", state: serverIdentified, server: "mine", keep: true},
	{rule: "mcp__theirs__ping", state: serverIdentified, server: "theirs", keep: true},
	{rule: "mcp__offered__ping", state: serverIdentified, server: "offered", keep: true},
	{rule: "mcp__unit__ping", state: serverIdentified, server: "unit", keep: true},
	{rule: "mcp__made__ping", state: serverIdentified, server: "made"},
	{rule: "mcp__made__*", state: serverIdentified, server: "made"},
	{rule: "mcp__unnamed__ping", state: serverUnidentified},
	{rule: "mcp__gone__ping", state: serverAbsent},
	{rule: "mcp__mine__ping(x)", state: serverIdentified, server: "mine", keep: true},
	{rule: "mcp__*", state: serverAbsent},
	{rule: "mcp__m*", state: serverAbsent},
	{rule: "*", state: serverAbsent},
}

func wantOwner(state serverState, server string) ruleOwner {
	o := ruleOwner{state: state}
	if server != "" {
		o.server = *coverServers()[server]
	}
	return o
}

// Whose tools a rule names and whether it can be kept, by the servers the
// session has and by whether it has a grants file at all.
func TestWhatASessionCanKeepARuleFor(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		o    Options
		file bool
	}{
		"a user directory": {o: Options{UserDir: "u"}, file: true},
		"none":             {o: Options{}},
		"bare":             {o: Options{UserDir: "u", Bare: []string{}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := &Session{opts: tc.o}
			for server, id := range coverServers() {
				s.setMCPIdentity(server, id)
			}
			for _, c := range coverCases {
				if got, want := s.ruleServer(c.rule), wantOwner(c.state, c.server); got != want {
					t.Errorf("%s names %+v, want %+v", c.rule, got, want)
				}
				if got := s.keepable(c.rule); got != (c.keep && tc.file) {
					t.Errorf("%s can be kept %v, want %v", c.rule, got, c.keep && tc.file)
				}
			}
			// What is read of the identities is a copy.
			ids := s.identities()
			if len(ids) != len(coverServers()) {
				t.Errorf("identities %v", ids)
			}
			delete(ids, "mine")
			if got := s.ruleServer("mcp__mine__ping"); got.state != serverIdentified {
				t.Errorf("a change to what was read changed the session's: %+v", got)
			}
		})
	}
}

// offerCases are the offers for a call of bash, by the words its GrantRule
// gives (nil: no GrantRule speaks for it) with coverServers connected:
// offered is the rule, saved whether "always" is offered with it.
var offerCases = []struct {
	name    string
	words   func() string
	offered string
	saved   bool
}{
	{name: "no GrantRule", offered: "bash", saved: true},
	{name: "no rule", words: func() string { return "" }},
	{name: "words that do not parse", words: func() string { return "bash(" }},
	{name: "two rules", words: func() string { return "bash(echo a) bash(echo b)" }},
	{name: "a rule", words: func() string { return "bash(echo:*)" }, offered: "bash(echo:*)", saved: true},
	{name: "a user's server", words: func() string { return "mcp__mine__ping" }, offered: "mcp__mine__ping", saved: true},
	{name: "a made workspace's server", words: func() string { return "mcp__made__ping" }, offered: "mcp__made__ping"},
	{name: "a server with no identity", words: func() string { return "mcp__unnamed__ping" }, offered: "mcp__unnamed__ping"},
	{name: "a server that is gone", words: func() string { return "mcp__gone__ping" }, offered: "mcp__gone__ping"},
	{name: "every server's", words: func() string { return "mcp__*" }, offered: "mcp__*"},
}

// The offer beside a pending call and beside a sub-agent's question.
func TestWhatIsOfferedBesideACall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const args = `{"command":"echo hi"}`
	held := func(t *testing.T, rules *policy.Settings) (*Session, string) {
		t.Helper()
		o := options(t, &scripted{calls: [][2]string{{"bash", args}}})
		o.Policy = rules
		s, err := New(ctx, o)
		must(t, err)
		t.Cleanup(func() { _ = s.Close() })
		_, err = s.Prompt(ctx, openresponses.UserText("go"))
		must(t, err)
		pending := s.State().Pending
		if len(pending) != 1 {
			t.Fatalf("pending %+v, want the call", pending)
		}
		for server, id := range coverServers() {
			s.setMCPIdentity(server, id)
		}
		return s, pending[0].Call.CallID
	}
	words := func(s *Session, fn func() string) {
		delete(s.grantRules, "bash")
		if fn != nil {
			s.grantRules["bash"] = func(context.Context, string, json.RawMessage) string { return fn() }
		}
	}

	t.Run("a pending call", func(t *testing.T) {
		s, id := held(t, confirmPolicy(t))
		dir := s.opts.UserDir
		for _, c := range offerCases {
			words(s, c.words)
			if got, want := s.GrantOffer(ctx, id), (GrantOffer{Rule: c.offered, Saved: c.saved}); got != want {
				t.Errorf("%s: offered %+v, want %+v", c.name, got, want)
			}
			s.opts.UserDir = ""
			if got, want := s.GrantOffer(ctx, id), (GrantOffer{Rule: c.offered}); got != want {
				t.Errorf("%s, no grants file: offered %+v, want %+v", c.name, got, want)
			}
			s.opts.UserDir = dir
		}
		words(s, nil)
		if got := s.GrantOffer(ctx, "another"); got != (GrantOffer{}) {
			t.Errorf("a call not pending: offered %+v", got)
		}
	})

	t.Run("a call a rule asks about", func(t *testing.T) {
		rules := confirmPolicy(t)
		rules.User = policy.Rules{Ask: []string{"bash"}}
		s, id := held(t, rules)
		for _, c := range offerCases {
			words(s, c.words)
			if got := s.GrantOffer(ctx, id); got != (GrantOffer{}) {
				t.Errorf("%s: offered %+v over a rule's ask", c.name, got)
			}
		}
	})

	t.Run("a sub-agent's question", func(t *testing.T) {
		s, _ := held(t, confirmPolicy(t))
		s.childAsked.add("child", askedFor{name: "bash", args: json.RawMessage(args)})
		question := func(id, name string) agentturn.Question {
			return agentturn.Question{Call: &agentturn.AskedCall{CallID: id, Name: name, Args: json.RawMessage(args)}}
		}
		for _, c := range offerCases {
			words(s, c.words)
			// Never "always": a question's grant is the session's alone.
			if got, want := s.QuestionOffer(ctx, question("child", "bash")), (GrantOffer{Rule: c.offered}); got != want {
				t.Errorf("%s: offered %+v, want %+v", c.name, got, want)
			}
		}
		words(s, nil)
		for name, q := range map[string]agentturn.Question{
			"a call the policy did not ask about": question("other", "bash"),
			"another tool's name":                 question("child", "write"),
			"no call":                             {},
		} {
			if got := s.QuestionOffer(ctx, q); got != (GrantOffer{}) {
				t.Errorf("%s: offered %+v", name, got)
			}
		}
	})

	// The second call of an ID takes the first's place: what it would be
	// offered is not offered with the first's question.
	t.Run("two sub-agents' calls of one ID", func(t *testing.T) {
		s, _ := held(t, confirmPolicy(t))
		s.grantRules["bash"] = func(_ context.Context, _ string, args json.RawMessage) string {
			var a struct{ Command string }
			if json.Unmarshal(args, &a) != nil || a.Command == "" {
				return "bash"
			}
			return "bash(" + a.Command + ")"
		}
		question := func(args string) agentturn.Question {
			return agentturn.Question{Call: &agentturn.AskedCall{CallID: "child", Name: "bash", Args: json.RawMessage(args)}}
		}
		first, second := `{"command":"ls"}`, `{"command":"rm x"}`
		s.childAsked.add("child", askedFor{name: "bash", args: json.RawMessage(first)})
		s.childAsked.add("child", askedFor{name: "bash", args: json.RawMessage(second)})
		if got := s.QuestionOffer(ctx, question(first)); got != (GrantOffer{}) {
			t.Errorf("the first's question is offered %+v", got)
		}
		if err := s.GrantQuestion(ctx, question(first), "bash(rm x)"); err == nil {
			t.Error("the second's rule was granted on the first's question")
		}
		// However its arguments are written.
		if got, want := s.QuestionOffer(ctx, question(`{ "command": "rm x" }`)), (GrantOffer{Rule: "bash(rm x)"}); got != want {
			t.Errorf("the second's question is offered %+v, want %+v", got, want)
		}
		// A call with no arguments at all is asked about with an empty object.
		s.childAsked.add("child", askedFor{name: "bash"})
		if got, want := s.QuestionOffer(ctx, question(`{}`)), (GrantOffer{Rule: "bash"}); got != want {
			t.Errorf("no arguments: offered %+v, want %+v", got, want)
		}
	})
}
