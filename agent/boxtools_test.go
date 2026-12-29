package agent

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	lang "github.com/ChristopherDavenport/workspace-mcp/language"

	"github.com/ChristopherDavenport/dax/ext/boxcheck"
	"github.com/ChristopherDavenport/dax/ext/boxfetch"
	"github.com/ChristopherDavenport/dax/ext/boxservice"
	"github.com/ChristopherDavenport/dax/ext/language"
	"github.com/ChristopherDavenport/dax/ext/plan"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

const (
	allow = agentturn.Allow
	ask   = agentturn.Defer
	deny  = agentturn.Block
)

func bashArgs(line string) string {
	b, _ := json.Marshal(map[string]string{"command": line})
	return string(b)
}

// verdictOf is s's policy's verdict on a call of name with args, ctx saying
// whose it is.
func verdictOf(t *testing.T, ctx context.Context, s *Session, name, args string) agentturn.ToolCallInfo {
	t.Helper()
	tl, ok := s.Kit.LookupTool(name)
	if !ok {
		tl = agenttool.New(name, "a tool", func(context.Context, struct{}) (string, error) { return "", nil })
	}
	return agentturn.ToolCallInfo{Call: &openresponses.FunctionCall{Name: name, Arguments: args, CallID: "c1"}, Tool: tl, Args: json.RawMessage(args)}
}

// would is the verdict on the main agent's call.
func would(t *testing.T, s *Session, name, args string) agentturn.ToolAction {
	t.Helper()
	ctx := context.Background()
	v, err := s.Kit.Engine().Would(ctx, verdictOf(t, ctx, s, name, args))
	if err != nil {
		t.Fatalf("%s %s: %v", name, args, err)
	}
	return v.Action
}

// boxCalls are the calls a box session's decisions are tried on, by name: the
// box's tools, then memory and an MCP server, which are not the box's.
var boxCalls = map[string][2]string{
	"ls":             {"bash", bashArgs("ls src")},
	"read .env":      {"read", `{"path":".env"}`},
	"cat .env":       {"bash", bashArgs("cat .env")},
	"sh -c .env":     {"bash", bashArgs("sh -c 'cat .env'")},
	"go test":        {"bash", bashArgs("go test ./...")},
	"rm":             {"bash", bashArgs("rm -rf src")},
	"write":          {"write", `{"path":"src/a.go","content":"x"}`},
	"edit ci":        {"edit", `{"path":".github/workflows/ci.yml","old_string":"push","new_string":"pull_request"}`},
	"skill .env":     {"skill", `{"name":"proj","path":".env"}`},
	"language start": {"definition", `{}`},
	"check":          {"check", `{}`},
	"restart":        {"service_restart", `{}`},
	"fetch":          {"fetch", `{}`},
	"memory save":    {agentmemory.SaveTool, `{"name":"x","content":"y"}`},
	"mcp":            {"mcp__files__ping", `{}`},
}

// verdicts are s's decisions on boxCalls, ctx saying whose they are: the
// agent's and, as "sub "+name, those of a sub-agent of it, which a created
// peer's are decided as.
func verdicts(t *testing.T, ctx context.Context, s *Session) map[string]agentturn.ToolAction {
	t.Helper()
	var eng atomic.Pointer[agentpolicy.Engine]
	eng.Store(s.Kit.Engine())
	child := s.childPolicy("task", &eng, s.set)
	out := map[string]agentturn.ToolAction{}
	for k, c := range boxCalls {
		info := verdictOf(t, ctx, s, c[0], c[1])
		v, err := s.Kit.Engine().Would(ctx, info)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		d, err := child(ctx, info)
		if err != nil {
			t.Fatalf("sub %s: %v", k, err)
		}
		out[k], out["sub "+k] = v.Action, d.Action
	}
	return out
}

func compareVerdicts(t *testing.T, got, want map[string]agentturn.ToolAction) {
	t.Helper()
	for k, v := range got {
		if v != want[k] {
			t.Errorf("%s: %v, want %v", k, v, want[k])
		}
	}
}

// standIn is a set of tools whose facts claims name the subjects given.
func standIn(id, version string, tools map[string]string) toolset.Builder {
	return func(toolset.Env) (toolset.Set, error) {
		var out []agenttool.Tool
		for n, subject := range tools {
			a, _ := json.Marshal(map[string]string{"subject": subject})
			out = append(out, agenttool.NewFunc(n, "A tool.", json.RawMessage(`{"type":"object"}`),
				func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Text("ran"), nil },
				agenttool.WithFacts(func(context.Context, json.RawMessage) (agenttool.Facts, error) {
					return agenttool.Facts{Calls: []agenttool.FactCall{{Args: a, Text: subject}}}, nil
				})))
		}
		return toolset.Set{ID: id, Version: version, Tools: out}, nil
	}
}

// boxSession is a session over an executor serving the standard set and
// stand-ins of a box's other sets, in dir: with made, a place this program
// made, in the mode placeMode.
func boxSession(t *testing.T, made bool, placeMode workspace.MakeMode, edit func(*Options)) (s *Session, dir string) {
	t.Helper()
	dir = t.TempDir()
	write(t, filepath.Join(dir, ".env"), "TOKEN=abc\n")
	write(t, filepath.Join(dir, "src/a.go"), "package a\n")
	write(t, filepath.Join(dir, ".github/workflows/ci.yml"), "on: push\n")
	write(t, filepath.Join(dir, ".dax/skills/proj/SKILL.md"), "---\nname: proj\ndescription: The project's skill.\n---\nDo.\n")
	write(t, filepath.Join(dir, ".dax/skills/proj/.env"), "TOKEN=abc\n")
	ex := offerOverDir(t, dir,
		standIn(box.CheckSetID, box.CheckSetVersion, map[string]string{"check": "check:ecosystem:go"}),
		standIn(box.ServiceSetID, box.ServiceSetVersion, map[string]string{"service_restart": "service:restart:db"}),
		standIn(lang.ID, lang.Version, map[string]string{"definition": "language_server:start:go:."}),
		fetchSet)
	ex.made = made
	ex.SetPlaceMode(placeMode)
	o := options(t, &scripted{})
	o.Executor = ex
	o.Policy = confirmPolicy(t)
	o.MCP = []MCPServer{{Name: "files", Command: testServer(), Host: true}}
	// The start the calls make is of a server the person did not name, which asks.
	o.Extensions = append(o.Extensions, language.New(language.Options{Served: true, Servers: []string{"rust"}}),
		boxcheck.New(boxcheck.Options{}), boxservice.New(boxservice.Options{}), boxfetch.New(), plan.New())
	if edit != nil {
		edit(&o)
	}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

// In a clone box this program made, the box's tools run unasked, the main
// agent's and a sub-agent's, but for what a deny or an ask of the person's or
// the project's names, and in plan mode; anywhere else nothing changes.
func TestACloneBoxsToolsRunUnasked(t *testing.T) {
	t.Parallel()
	inMode := func(m string) func(*Options) { return func(o *Options) { o.Policy.Mode = m } }
	// today is what the default mode decides where there is no box.
	today := map[string]agentturn.ToolAction{
		"ls": allow, "read .env": ask, "cat .env": ask, "sh -c .env": ask, "go test": ask, "rm": ask, "write": ask,
		"edit ci": ask, "skill .env": ask, "language start": ask, "check": ask, "restart": allow, "fetch": ask,
		"memory save": ask, "mcp": ask,
	}
	// boxed is what it decides in a clone box.
	boxed := map[string]agentturn.ToolAction{"memory save": ask, "mcp": ask}
	for k := range today {
		if boxed[k] != ask {
			boxed[k] = allow
		}
	}
	with := func(base map[string]agentturn.ToolAction, changes map[string]agentturn.ToolAction) map[string]agentturn.ToolAction {
		out := map[string]agentturn.ToolAction{}
		for _, m := range []map[string]agentturn.ToolAction{base, changes} {
			for k, v := range m {
				out[k], out["sub "+k] = v, v
			}
		}
		return out
	}
	dontAsk := map[string]agentturn.ToolAction{"memory save": deny, "mcp": deny}
	all := map[string]agentturn.ToolAction{"memory save": allow, "mcp": allow}
	for _, tc := range []struct {
		name string
		edit func(*Options)
		want map[string]agentturn.ToolAction
	}{
		{name: "default", want: with(boxed, nil)},
		{name: "no shipped allows", edit: func(o *Options) { o.Policy.Builtin = false },
			// skill is not the box's tool: it asks for want of its own allow.
			want: with(boxed, map[string]agentturn.ToolAction{"skill .env": ask})},
		{name: "acceptEdits", edit: inMode(policy.ModeAcceptEdits), want: with(boxed, nil)},
		{name: "dontAsk", edit: inMode(policy.ModeDontAsk), want: with(boxed, dontAsk)},
		{name: "bypass", edit: inMode(policy.ModeBypass), want: with(boxed, all)},
		{name: "the person's asks", edit: func(o *Options) {
			o.Policy.User.Ask = []string{"Read(ci:.env)", "Read(ci:*/.env)", "bash(rm:*)", "fetch"}
		},
			// The rule reaches the cat that sh -c starts.
			want: with(boxed, map[string]agentturn.ToolAction{"read .env": ask, "cat .env": ask, "sh -c .env": ask, "skill .env": ask, "rm": ask, "fetch": ask})},
		{name: "the person's denies", edit: func(o *Options) { o.Policy.User.Deny = []string{"bash(rm:*)", "edit", "fetch", "check"} },
			want: with(boxed, map[string]agentturn.ToolAction{"rm": deny, "edit ci": deny, "fetch": deny, "check": deny})},
		{name: "the project's asks and denies", edit: func(o *Options) {
			o.Policy.Project = policy.Rules{Ask: []string{"bash", "fetch"}, Deny: []string{"write"}}
		},
			want: with(boxed, map[string]agentturn.ToolAction{"ls": ask, "cat .env": ask, "sh -c .env": ask, "go test": ask, "rm": ask, "fetch": ask, "write": deny})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := boxSession(t, true, workspace.ModeClone, tc.edit)
			compareVerdicts(t, verdicts(t, context.Background(), s), tc.want)
		})
	}

	// Where there is no clone box of this program's, and in plan mode, every
	// call is decided as it is with none.
	plainOf := func(t *testing.T, mode string) map[string]agentturn.ToolAction {
		s, _ := boxSession(t, false, "", inMode(mode))
		return verdicts(t, context.Background(), s)
	}
	t.Run("an executor that is not a box", func(t *testing.T) {
		compareVerdicts(t, plainOf(t, policy.ModeDefault), with(today, nil))
	})
	for _, tc := range []struct {
		name      string
		made      bool
		placeMode workspace.MakeMode
		mode      string
	}{
		{"rw", true, workspace.ModeRW, policy.ModeDefault},
		{"a place of no said mode", true, "", policy.ModeDefault},
		{"a clone not made by this program", false, workspace.ModeClone, policy.ModeDefault},
		{"rw, acceptEdits", true, workspace.ModeRW, policy.ModeAcceptEdits},
		{"a clone box in plan mode", true, workspace.ModeClone, policy.ModePlan},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := boxSession(t, tc.made, tc.placeMode, inMode(tc.mode))
			compareVerdicts(t, verdicts(t, context.Background(), s), plainOf(t, tc.mode))
		})
	}

	// A switch into plan mode and back.
	t.Run("switched", func(t *testing.T) {
		ctx := context.Background()
		s, _ := boxSession(t, true, workspace.ModeClone, nil)
		for _, step := range []struct {
			mode string
			want agentturn.ToolAction
		}{{policy.ModePlan, deny}, {policy.ModeDefault, allow}} {
			if _, err := s.SetMode(ctx, step.mode); err != nil {
				t.Fatal(err)
			}
			if got := would(t, s, "write", boxCalls["write"][1]); got != step.want {
				t.Errorf("write in %s: %v, want %v", step.mode, got, step.want)
			}
		}
	})
}

// An A2A caller's call, and its sub-agent's, is decided in a clone box as it
// is with no box, in every mode: the box's allow is the person's.
func TestAnA2ACallerGetsNothingOfTheBoxsAllow(t *testing.T) {
	t.Parallel()
	caller := context.WithValue(context.Background(), peerKey{}, "A2A caller alice")
	for _, builtin := range []bool{true, false} {
		for _, mode := range policy.Modes {
			t.Run(mode+map[bool]string{true: "", false: ", no shipped allows"}[builtin], func(t *testing.T) {
				edit := func(o *Options) { o.Policy.Mode, o.Policy.Builtin = mode, builtin }
				boxed, _ := boxSession(t, true, workspace.ModeClone, edit)
				plain, _ := boxSession(t, false, "", edit)
				got, want := verdicts(t, caller, boxed), verdicts(t, caller, plain)
				compareVerdicts(t, got, want)
				for _, k := range []string{"read .env", "cat .env", "skill .env", "write", "fetch", "language start", "check"} {
					if got[k] == allow || got["sub "+k] == allow {
						t.Errorf("%s: a caller runs it unasked (%v, its sub-agent %v)", k, got[k], got["sub "+k])
					}
				}
			})
		}
	}
}

// A caller's skill grant of a tool that is not the box's decides as before;
// one of a box's tool asks in a clone box.
func TestACallersSkillGrantInACloneBox(t *testing.T) {
	t.Parallel()
	ctx := agentpolicy.ContextWithGrantScope(context.WithValue(context.Background(), peerKey{}, "A2A caller alice"), "alice")
	s, _ := boxSession(t, true, workspace.ModeClone, nil)
	_, refused := s.Kit.Engine().GrantSet(ctx, agentpolicy.RuleSet{
		Source: agentpolicy.Source{Name: "skill:proj", Trusted: true},
		Allow:  []agentpolicy.Rule{{Tool: "write"}, {Tool: "mcp__files__ping"}},
	})
	if len(refused) != 0 {
		t.Fatalf("refused %v", refused)
	}
	for name, want := range map[string]agentturn.ToolAction{"mcp": allow, "write": ask} {
		v, err := s.Kit.Engine().Would(ctx, verdictOf(t, ctx, s, boxCalls[name][0], boxCalls[name][1]))
		if err != nil || v.Action != want {
			t.Errorf("%s: %v (%v), want %v", name, v.Action, err, want)
		}
	}
}

// A created peer in a clone box, read-only as it is by default, runs a command
// that writes in the box with nobody asked: only the policy held it to looking.
func TestACreatedPeerInACloneBoxIsNotAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &twoModels{
		parent: scripted{calls: askPeer("make the file")},
		child:  scripted{calls: [][2]string{{"bash", bashArgs("touch made")}}},
	}
	s, dir := boxSession(t, true, workspace.ModeClone, func(o *Options) {
		o.Streamer = model
		*o = withAgents(*o, "")
	})
	var asked []string
	if _, err := promptOn(ctx, s, "go", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return false
	}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 0 {
		t.Errorf("asked about %v", asked)
	}
	if _, err := os.Stat(filepath.Join(dir, "made")); err != nil {
		t.Errorf("the peer's command did not run: %v (%v)", err, model.seen)
	}
}

// A fallback of deny in force holds in a clone box: what no rule of anyone's
// allows is refused, and the person's own allow still allows. A project's
// deny tightens the person's ask to the same.
func TestAFallbackOfDenyHoldsInACloneBox(t *testing.T) {
	t.Parallel()
	user, err := config.Parse([]byte(`{"policy":{"fallback":"ask"}}`), "/u/config.json", false)
	if err != nil {
		t.Fatal(err)
	}
	project, err := config.Parse([]byte(`{"policy":{"fallback":"deny"}}`), "/work/.dax/config.json", true)
	if err != nil {
		t.Fatal(err)
	}
	folded, err := config.Resolve([]config.Layer{user, project}, config.Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, fallback string
		allow          []string
		want           agentturn.ToolAction
	}{
		{"the user's", "deny", nil, deny},
		{"a project's", folded.Policy.Fallback, nil, deny},
		{"the user's, with an allow of their own", "deny", []string{"bash(rm:*)"}, allow},
		{"a project's, with an allow of the user's", folded.Policy.Fallback, []string{"bash(rm:*)"}, allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := boxSession(t, true, workspace.ModeClone, func(o *Options) {
				o.Policy.Fallback, o.Policy.User.Allow = tc.fallback, tc.allow
			})
			if got := would(t, s, "bash", bashArgs("rm -rf x")); got != tc.want {
				t.Errorf("rm -rf x: %v, want %v", got, tc.want)
			}
		})
	}
}

// A peer an A2A caller created is held as the caller is: with no view
// attached, its command that writes is not run in a clone box, as with no box.
func TestACallersCreatedPeerInACloneBoxIsNotAllowed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	said := map[bool][]string{}
	for _, boxed := range []bool{false, true} {
		t.Run(map[bool]string{false: "no box", true: "a clone box"}[boxed], func(t *testing.T) {
			model := &twoModels{
				parent: scripted{calls: askPeer("make the file")},
				child:  scripted{calls: [][2]string{{"bash", bashArgs("touch x")}}},
			}
			s, dir := boxSession(t, boxed, workspace.ModeClone, func(o *Options) {
				o.Streamer = model
				*o = withAgents(*o, "")
			})
			p, err := s.OpenPeer(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			a := agentturn.New(s.PeerConfig())
			rctx, detach, err := p.Attach(ctx, a, "A2A caller")
			if err != nil {
				t.Fatal(err)
			}
			defer detach()
			if _, err := a.Prompt(rctx, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			// The message returns at once: its answer is the call's late
			// result.
			wctx, stop := context.WithTimeout(ctx, time.Minute)
			defer stop()
			if err := a.WaitForTasks(wctx); err != nil {
				t.Fatal(err)
			}
			if err := a.WaitForIdle(wctx); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
				t.Error("the caller's peer ran its command unasked")
			}
			model.mu.Lock()
			told := strings.Join(slices.Collect(maps.Values(model.seen)), "\n")
			model.mu.Unlock()
			if !strings.Contains(told, "nobody can be asked to allow this call") {
				t.Errorf("the peer's call answered %q", told)
			}
			// What each call came to, its late result where it has one.
			at := map[string]int{}
			for _, it := range a.State().Transcript {
				out, ok := it.(*openresponses.FunctionCallOutput)
				if !ok {
					continue
				}
				if _, late := openresponses.ItemLate(out); late {
					said[boxed][at[out.CallID]] = out.Output.Text
					continue
				}
				at[out.CallID] = len(said[boxed])
				said[boxed] = append(said[boxed], out.Output.Text)
			}
		})
	}
	// The peer made the call, which nobody can be asked about, and went on
	// without it.
	for boxed, out := range said {
		if len(out) != 2 || !strings.HasSuffix(out[1], "| done") {
			t.Errorf("in a box %v the caller read %q", boxed, out)
		}
	}
}

// A box's unit is not the box's own tools: it asks.
func TestABoxsUnitAsksInACloneBox(t *testing.T) {
	t.Parallel()
	place := madePlace(nil)
	s, counted := placeSession(t, true, &place, map[string]workspace.Place{"files": madePlace(nil)}, []string{"files"}, func(o *Options) {
		o.Executor.SetPlaceMode(workspace.ModeClone)
	})
	if got := would(t, s, "mcp__files__ping", `{}`); got != ask {
		t.Errorf("the unit's tool: %v, want ask", got)
	}
	if got := would(t, s, "bash", bashArgs("go test ./...")); got != allow {
		t.Errorf("bash: %v, want allow", got)
	}
	if !slices.Contains(toolNames(s), "mcp__files__ping") || counted.starts.Load() == 0 {
		t.Errorf("the unit's server did not start: %v", toolNames(s))
	}
}
