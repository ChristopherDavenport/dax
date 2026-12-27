package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
)

// lintSet is the set acme/lint, one tool, check, whose call answers
// "check ran" (fn).
func lintSet(toolset.Env) (toolset.Set, error) {
	return toolset.Set{ID: "acme/lint", Version: "1", Tools: []agenttool.Tool{fn("check", nil)}}, nil
}

// lintExecutor is an executor offering the standard set, which the
// session's coding extension claims, and the set acme/lint, which no
// extension claims. Its tools run in this process over dir.
func lintExecutor(t *testing.T, dir string, sets ...toolset.Builder) connect.Executor {
	t.Helper()
	x, err := connect.InProcess(toolset.Env{Workspace: localWorkspace(t, dir)}, append([]toolset.Builder{toolset.Standard(), lintSet}, sets...)...)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// A tool of a set no extension claims is named under its set's prefix,
// with each character outside [a-zA-Z0-9_-] as `_`.
func TestAnUnclaimedSetsPrefixIsItsIDWithOnlyNameCharacters(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ set, tool, want string }{
		{"acme/lint", "check", "acme_lint__check"},
		{"dax/nobody", "deploy", "dax_nobody__deploy"},
		{"workspace-mcp/standard", "read", "workspace-mcp_standard__read"},
		{"a.b c", "x", "a_b_c__x"},
		{"é/x", "y", "__x__y"},
	} {
		if got := unclaimedName(tc.set, tc.tool); got != tc.want {
			t.Errorf("%s %s: %q, want %q", tc.set, tc.tool, got, tc.want)
		}
	}
}

// A call of the prefixed tool is offered beside the standard set, which
// the coding extension claims and so keeps its own names, asks under the
// default policy, and runs in the executor under the tool's own name.
func TestAnUnclaimedToolIsOfferedUnderItsPrefixAndAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &scripted{calls: [][2]string{{"acme_lint__check", `{}`}}}
	o := options(t, model)
	o.executor = lintExecutor(t, o.Dir)
	o.Policy = confirmPolicy(t)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	names := toolNames(s)
	if !slices.Contains(names, "acme_lint__check") || slices.Contains(names, "check") {
		t.Fatalf("the session offers %v, want acme_lint__check and not check", names)
	}
	if !slices.Contains(names, "read") {
		t.Errorf("the coding extension's read is not offered: %v", names)
	}
	var asked []string
	if _, err := promptOn(ctx, s, "lint it", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, []string{"acme_lint__check"}) {
		t.Errorf("asked about %v, want the unclaimed tool, which asks by default", asked)
	}
	if outs := outputs(s); len(outs) != 1 || outs[0] != "check ran" {
		t.Errorf("outputs %q, want the executor's answer to check", outs)
	}
}

// The user's rules name the prefixed tool as they name an MCP server's:
// an allow of its exact name runs it unasked, a glob in the deny list
// refuses it, and a project's allow of it is withheld, since a project's
// rules are untrusted.
func TestAUserRuleNamingAnUnclaimedToolDecidesIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		rules func(*policy.Settings)
		asked bool
		ran   bool
	}{
		{"allowed by name", func(p *policy.Settings) { p.User.Allow = []string{"acme_lint__check"} }, false, true},
		{"denied by a glob", func(p *policy.Settings) { p.User.Deny = []string{"acme_lint__*"} }, false, false},
		{"a project's allow is withheld", func(p *policy.Settings) { p.Project.Allow = []string{"acme_lint__check"} }, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			model := &scripted{calls: [][2]string{{"acme_lint__check", `{}`}}}
			o := options(t, model)
			o.executor = lintExecutor(t, o.Dir)
			p := confirmPolicy(t)
			tc.rules(p)
			o.Policy = p
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var asked []string
			if _, err := promptOn(ctx, s, "lint it", func(c *openresponses.FunctionCall, _ string) bool {
				asked = append(asked, c.Name)
				return true
			}); err != nil {
				t.Fatal(err)
			}
			if got := len(asked) > 0; got != tc.asked {
				t.Errorf("asked %v, want asked %v", asked, tc.asked)
			}
			outs := outputs(s)
			if len(outs) != 1 {
				t.Fatalf("outputs %q, want one", outs)
			}
			if ran := outs[0] == "check ran"; ran != tc.ran {
				t.Errorf("ran %v, want %v: output %q", ran, tc.ran, outs[0])
			}
		})
	}
}

// A tool of an unclaimed set keeps its stamp: only the standard set's
// tools are workspace-mcp's, which stamp and so have the stamp taken out
// for the person. The session's set is bound as boundStandard binds it,
// the standard set beside a set of another ID, whose lookup is the
// unclaimed tool.
func TestAnUnclaimedToolKeepsItsStamp(t *testing.T) {
	t.Parallel()
	args := json.RawMessage(`{"command":"ls","stamp":"plan-1"}`)
	s := &Session{set: boundStandard(t)}
	if got := s.unstamped("read", args); string(got) != `{"command":"ls"}` {
		t.Errorf("a standard tool's unstamped %s, want the stamp taken out", got)
	}
	if got := s.unstamped("lookup", args); string(got) != string(args) {
		t.Errorf("an unclaimed tool's unstamped %s, want the stamp kept: %s", got, args)
	}
}

// A tool of an unclaimed set whose prefixed name an extension owns
// refuses the session's start, and the error names both.
func TestAnUnclaimedToolNamedAsAnExtensionsRefusesStart(t *testing.T) {
	t.Parallel()
	o := options(t, &scripted{})
	o.Extensions = append(o.Extensions, extension.Extension{Name: "other", Owns: []string{"acme_lint__check"}})
	o.executor = lintExecutor(t, o.Dir)
	s, err := New(context.Background(), o)
	if err == nil {
		s.Close()
		t.Fatal("the session started with two tools of one name")
	}
	for _, want := range []string{"acme_lint__check", "acme/lint", "extension other"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to name %q", err, want)
		}
	}
}

// Two unclaimed sets whose tools have one prefixed name refuse the
// session's start, and the error names it. Their executor names differ
// (x__y and y), so the executor takes both; the prefixes are a/b and
// a_b__x, which both give a_b__x__y.
func TestTwoUnclaimedToolsWithOnePrefixedNameRefuseStart(t *testing.T) {
	t.Parallel()
	slash := func(toolset.Env) (toolset.Set, error) {
		return toolset.Set{ID: "a/b", Version: "1", Tools: []agenttool.Tool{fn("x__y", nil)}}, nil
	}
	under := func(toolset.Env) (toolset.Set, error) {
		return toolset.Set{ID: "a_b__x", Version: "1", Tools: []agenttool.Tool{fn("y", nil)}}, nil
	}
	o := options(t, &scripted{})
	o.executor = lintExecutor(t, o.Dir, slash, under)
	s, err := New(context.Background(), o)
	if err == nil {
		s.Close()
		t.Fatal("the session started with two sets' tools of one prefixed name")
	}
	if !strings.Contains(err.Error(), "a_b__x__y") {
		t.Errorf("err = %v, want it to name a_b__x__y", err)
	}
}

// namedSet is the set acme/names, one tool named tool, which answers
// "tool ran".
func namedSet(tool string) toolset.Builder {
	return func(toolset.Env) (toolset.Set, error) {
		return toolset.Set{ID: "acme/names", Version: "1", Tools: []agenttool.Tool{fn(tool, nil)}}, nil
	}
}

// An unclaimed tool's name, its set's prefix included, is checked where
// it is offered: a session whose tool would take a name the policy or a
// provider cannot take does not start, and the error names the set, the
// executor's name and the rule. A name of 64 characters is taken.
func TestAnUnclaimedToolsNameIsCheckedBeforeItIsOffered(t *testing.T) {
	t.Parallel()
	prefix := unclaimedName("acme/names", "")
	for _, tc := range []struct {
		name string
		tool string
		ok   bool
	}{
		{"a star", "*", false},
		{"a dotted name", "a.b", false},
		{"65 characters with the prefix", strings.Repeat("x", 65-len(prefix)), false},
		{"64 characters with the prefix", strings.Repeat("x", 64-len(prefix)), true},
		{"an empty name", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t, &scripted{})
			x, err := connect.InProcess(toolset.Env{Workspace: localWorkspace(t, o.Dir)}, toolset.Standard(), namedSet(tc.tool))
			if err != nil {
				t.Fatal(err)
			}
			o.executor = x
			s, err := New(context.Background(), o)
			if tc.ok {
				if err != nil {
					t.Fatalf("the session did not start: %v", err)
				}
				s.Close()
				return
			}
			if err == nil {
				s.Close()
				t.Fatal("the session started with a tool whose name is refused")
			}
			for _, want := range []string{"acme/names", fmt.Sprintf("%q", tc.tool), unclaimedNameRule} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to name %q", err, want)
				}
			}
		})
	}
}

// offerOver serves sets beside the standard set over an offer, in
// memory, and connects to it as a session's executor, over the wire
// dax execute's offering uses: the sets' tools, their facts, replays and
// tasks cross it.
func offerOver(t *testing.T, sets ...toolset.Builder) *Executor {
	t.Helper()
	return offerOverDir(t, t.TempDir(), sets...)
}

// offerOverDir is offerOver acting in dir.
func offerOverDir(t *testing.T, dir string, sets ...toolset.Builder) *Executor {
	t.Helper()
	ctx := context.Background()
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	srv, err := offer.NewServer(offer.ServeOptions{Name: "workspace-mcp", Version: "test", Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"}, Processes: true},
		toolset.Env{Workspace: ws}, append([]toolset.Builder{toolset.Standard()}, sets...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	ex, err := connectExecutor(ctx, dialOnce(ct), connect.ConnectOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	return ex
}

// offeredOptions is options on model, with the executor ex as its
// executor. Only dax-coding is given, as the stamp test gives it: its
// tools are the executor's, and none is built in this process.
func offeredOptions(t *testing.T, model openresponses.Streamer, ex *Executor) Options {
	o := options(t, model)
	var coding []extension.Extension
	for _, e := range o.Extensions {
		if e.Name != codingExtension {
			continue
		}
		e.Tools = func(extension.ToolEnv) []agenttool.Tool {
			t.Errorf("dax-coding's Tools were built in the session's process")
			return nil
		}
		coding = append(coding, e)
	}
	o.Extensions = coding
	o.Executor = ex
	o.Policy = confirmPolicy(t)
	return o
}

// checkSet is the set acme/lint, one tool, check, which answers "check
// ran". Its facts claim names check by the executor's name, which is the
// tool itself.
func checkSet(toolset.Env) (toolset.Set, error) {
	check := agenttool.NewFunc("check", "Check a thing.", json.RawMessage(`{"type":"object"}`),
		func(context.Context, agenttool.Call) (agenttool.Result, error) {
			return agenttool.Text("check ran"), nil
		},
		agenttool.WithFacts(func(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
			return agenttool.Facts{Calls: []agenttool.FactCall{{Tool: "check", Args: args}}}, nil
		}))
	return toolset.Set{ID: "acme/lint", Version: "1", Tools: []agenttool.Tool{check}}, nil
}

// A claim that names its own tool by the executor's name is the tool the
// session offers: a user's allow of the prefixed name runs the call
// unasked, as it would a tool of an extension.
func TestAnUnclaimedToolsClaimOfItselfIsItsOwn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &scripted{calls: [][2]string{{"acme_lint__check", `{}`}}}
	o := offeredOptions(t, model, offerOver(t, checkSet))
	p := confirmPolicy(t)
	p.User.Allow = []string{"acme_lint__check"}
	o.Policy = p
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var asked []string
	if _, err := promptOn(ctx, s, "check it", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 0 {
		t.Errorf("asked about %v, want the allowed tool to run unasked", asked)
	}
	if outs := outputs(s); len(outs) != 1 || outs[0] != "check ran" {
		t.Errorf("outputs %q, want check ran", outs)
	}
}

// The renaming reads a claim of an unclaimed tool, by Facts and by
// BatchFacts, under the executor's name and with the claim's own name made
// the tool itself. A session reaches the one or the other by how it reads a
// response's calls, so both are read here.
func TestTheRenamingReadsAClaimOfItsOwnNameAsTheTool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ex := offerOver(t, checkSet)
	r := newRenaming(ex.r, map[string]bool{})
	if _, err := r.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	c := connect.Call{Tool: "acme_lint__check", Call: agenttool.Call{ID: "c", Args: json.RawMessage(`{}`)}}
	want := []agenttool.FactCall{{Tool: "", Args: json.RawMessage(`{}`)}}
	f, err := r.Facts(ctx, c)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if !slices.EqualFunc(f.Calls, want, func(a, b agenttool.FactCall) bool { return a.Tool == b.Tool && string(a.Args) == string(b.Args) }) {
		t.Errorf("Facts calls %+v, want the tool itself: %+v", f.Calls, want)
	}
	facts, errs, err := r.BatchFacts(ctx, []connect.Call{c})
	if err != nil || errs[0] != nil {
		t.Fatalf("BatchFacts: %v, %v", err, errs)
	}
	if !slices.EqualFunc(facts[0].Calls, want, func(a, b agenttool.FactCall) bool { return a.Tool == b.Tool && string(a.Args) == string(b.Args) }) {
		t.Errorf("BatchFacts calls %+v, want the tool itself: %+v", facts[0].Calls, want)
	}
}

// namedReplays is elsewhere that is a connect.TaskResumer and records the
// tool name each Replay and ResumeTask is asked under.
type namedReplays struct {
	*elsewhere
	mu      sync.Mutex
	replays []string
	resumes []string
}

func (x *namedReplays) Replay(_ context.Context, c connect.Call) agenttool.Replay {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.replays = append(x.replays, c.Tool)
	return agenttool.ReplaySafe
}

func (x *namedReplays) ResumeTask(_ context.Context, tool string, started agenttool.Background) (agenttool.Task, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.resumes = append(x.resumes, tool)
	return jobTask{id: started.ID, done: make(chan struct{})}, nil
}

// The renaming asks an executor's Replay and ResumeTask under the tool's
// own name, not the prefixed one the session offers, and hands back what
// the executor answers. An executor that is not a TaskResumer finds no
// task, which is agenttool.ErrTaskLost.
func TestTheRenamingMapsReplayAndResumeBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	x := &namedReplays{elsewhere: &elsewhere{ext: "acme"}}
	r := newRenaming(x, map[string]bool{})
	tools, err := r.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Name() == "deploy" {
		t.Fatalf("the tools are %v, want one renamed under its prefix", tools)
	}
	name := tools[0].Name()
	c := connect.Call{Tool: name, Call: agenttool.Call{ID: "c", Args: json.RawMessage(`{}`)}}
	if got := r.Replay(ctx, c); got != agenttool.ReplaySafe {
		t.Errorf("Replay = %v, want the executor's answer", got)
	}
	started := agenttool.Background{Phase: agenttool.BackgroundStarted, Kind: agenttool.BackgroundKindTask, ID: "t1"}
	task, err := r.ResumeTask(ctx, name, started)
	if err != nil || task == nil || task.ID() != "t1" {
		t.Errorf("ResumeTask = %v, %v; want the executor's task t1", task, err)
	}
	x.mu.Lock()
	if !slices.Equal(x.replays, []string{"deploy"}) || !slices.Equal(x.resumes, []string{"deploy"}) {
		t.Errorf("the executor was asked Replay %v and ResumeTask %v, want deploy for both", x.replays, x.resumes)
	}
	x.mu.Unlock()

	plain := newRenaming(&elsewhere{ext: "acme"}, map[string]bool{})
	if _, err := plain.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := plain.ResumeTask(ctx, name, started); !errors.Is(err, agenttool.ErrTaskLost) {
		t.Errorf("ResumeTask on an executor that is not a TaskResumer = %v, want ErrTaskLost", err)
	}
}

// boardSet is the set acme/jobs, the board's job tool. Its facts claim
// says each call touches the path secret.txt, which is the subject a
// user's rule decides the call on; it replays safely.
func boardSet(board *jobBoard) toolset.Builder {
	return func(toolset.Env) (toolset.Set, error) {
		job := board.job(
			agenttool.WithFacts(func(context.Context, json.RawMessage) (agenttool.Facts, error) {
				return agenttool.Facts{Calls: []agenttool.FactCall{{Args: json.RawMessage(`{"path":"secret.txt"}`)}}}, nil
			}),
			agenttool.WithReplay(func(context.Context, json.RawMessage) agenttool.Replay { return agenttool.ReplaySafe }))
		return toolset.Set{ID: "acme/jobs", Version: "1", Tools: []agenttool.Tool{job}}, nil
	}
}

// The facts of an unclaimed tool reach the policy under its prefixed name,
// over the wire: its claim names the path secret.txt, and the user's rule
// by the tool's name decides the call. An allow runs the job unasked and a
// deny refuses it unasked; a claim the session cannot read under the
// renamed name would block the call instead. A rule can name only the tool
// here: an unclaimed tool has no matcher, so a rule on the path does not
// build.
func TestAnUnclaimedToolsFactsReachThePolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		rules func(*policy.Settings)
		ran   bool
	}{
		{"allowed by name runs unasked", func(p *policy.Settings) { p.User.Allow = []string{"acme_jobs__job"} }, true},
		{"denied by name is refused unasked", func(p *policy.Settings) { p.User.Deny = []string{"acme_jobs__job"} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			board := &jobBoard{jobs: map[string]chan struct{}{}}
			model := &scripted{calls: [][2]string{{"acme_jobs__job", `{"id":"j1"}`}}}
			o := offeredOptions(t, model, offerOver(t, boardSet(board)))
			p := confirmPolicy(t)
			tc.rules(p)
			o.Policy = p
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var asked []string
			if _, err := promptOn(ctx, s, "start a job", func(c *openresponses.FunctionCall, _ string) bool {
				asked = append(asked, c.Name)
				return false
			}); err != nil {
				t.Fatal(err)
			}
			if len(asked) != 0 {
				t.Errorf("asked about %v, want the rule to decide it", asked)
			}
			outs := outputs(s)
			if len(outs) != 1 {
				t.Fatalf("outputs %q, want one", outs)
			}
			if ran := strings.Contains(outs[0], "queued"); ran != tc.ran {
				t.Errorf("ran %v, want %v: output %q", ran, tc.ran, outs[0])
			}
		})
	}
}
