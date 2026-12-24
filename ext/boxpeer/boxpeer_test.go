package boxpeer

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
	"github.com/ChristopherDavenport/dax/tool"
)

type fakeClone struct {
	handle     string
	place      bool
	busy       bool
	handedOver int
	err        error
}

func (c *fakeClone) Handle() string { return c.handle }
func (c *fakeClone) HasPlace() bool { return c.place }
func (c *fakeClone) Busy() bool     { return c.busy }
func (c *fakeClone) Handover(context.Context) error {
	if c.err != nil {
		return c.err
	}
	c.handedOver++
	c.place = false
	return nil
}

// fakePlaces lists what it holds and records what is brought.
type fakePlaces struct {
	extension.Places
	list    []workspace.DerivedChild
	brought []string
	// fail is what Bring answers.
	fail error
}

func (p *fakePlaces) Derived(context.Context) ([]workspace.DerivedChild, error) { return p.list, nil }

func (p *fakePlaces) State(_ context.Context, handle string) (string, error) {
	for _, d := range p.list {
		if d.ID == handle {
			return string(d.State), nil
		}
	}
	return extension.PlaceStateGone, nil
}

func (p *fakePlaces) Bring(_ context.Context, handle string) (workspace.Brought, error) {
	if p.fail != nil {
		return workspace.Brought{}, p.fail
	}
	p.brought = append(p.brought, handle)
	return workspace.Brought{Repos: []workspace.BroughtRepo{{Path: ".", Refs: []workspace.BroughtRef{{Name: "refs/heads/brought/" + handle + "/main", OID: "abc"}}}}}, nil
}

func call(t *testing.T, ctx context.Context, p *fakePlaces, c *fakeClone, name, args string) (string, error) {
	t.Helper()
	r := NewRegistry()
	files := &tool.Files{}
	if c != nil {
		r.Add(files, c.handle, c)
	}
	ts := newTools(p, r, files)
	i := slices.IndexFunc(ts, func(tl agenttool.Tool) bool { return tl.Name() == name })
	res, err := ts[i].Execute(ctx, agenttool.Call{Args: json.RawMessage(args)})
	return tool.Text(res), err
}

func held(id string) []workspace.DerivedChild {
	return []workspace.DerivedChild{{ID: id, State: workspace.StateHeld, Held: []workspace.BroughtRepo{{Path: ".", Refs: []workspace.BroughtRef{{Name: "refs/returned/heads/main", OID: "abc"}}}}}}
}

// bring hands over an idle peer that still has its place, and says so; a peer in the
// middle of a run is not handed over and the call is refused; a place not held, one
// that is not the session's among them, is not brought.
func TestBring(t *testing.T) {
	ctx := context.Background()
	p := &fakePlaces{list: held("aaaaaaaaaaaa")}
	idle := &fakeClone{handle: "aaaaaaaaaaaa", place: true}
	out, err := call(t, ctx, p, idle, "bring", `{"handle":"aaaaaaaaaaaa"}`)
	if err != nil || idle.handedOver != 1 || !strings.Contains(out, "aaaaaaaaaaaa was idle with its place still open, so its own session returned first") || !strings.Contains(out, `"refs/heads/brought/aaaaaaaaaaaa/main"`) {
		t.Errorf("an idle peer: %q, %v, handed over %d times", out, err, idle.handedOver)
	}
	busy := &fakeClone{handle: "aaaaaaaaaaaa", place: true, busy: true}
	if _, err := call(t, ctx, p, busy, "bring", `{"handle":"aaaaaaaaaaaa"}`); err == nil || err.Error() != "the peer is still working; wait for its answer" || busy.handedOver != 0 {
		t.Errorf("a working peer: %v, handed over %d times", err, busy.handedOver)
	}
	failing := &fakeClone{handle: "aaaaaaaaaaaa", place: true, err: errors.New("the return failed")}
	if _, err := call(t, ctx, p, failing, "bring", `{"handle":"aaaaaaaaaaaa"}`); err == nil || !strings.Contains(err.Error(), "the return failed") {
		t.Errorf("a failed hand-over: %v", err)
	}
	// A peer that has moved on is not handed over for an earlier place.
	moved := &fakeClone{handle: "bbbbbbbbbbbb", place: true, busy: true}
	if _, err := call(t, ctx, p, moved, "bring", `{"handle":"aaaaaaaaaaaa"}`); err != nil || moved.handedOver != 0 {
		t.Errorf("an earlier place: %v, handed over %d times", err, moved.handedOver)
	}
	for _, tc := range []struct {
		state workspace.DerivedState
		want  string
	}{
		{workspace.StateWorking, "aaaaaaaaaaaa is working, not held, so nothing is brought: derived lists"},
		{workspace.StateResting, "aaaaaaaaaaaa is resting, not held"},
		{workspace.StateGone, "aaaaaaaaaaaa is over, or not one of this session's, not held"},
		{"", "cccccccccccc is over, or not one of this session's, not held"},
	} {
		p := &fakePlaces{list: []workspace.DerivedChild{{ID: "aaaaaaaaaaaa", State: tc.state}}}
		handle := "aaaaaaaaaaaa"
		if tc.state == "" {
			handle = "cccccccccccc"
		}
		if _, err := call(t, ctx, p, nil, "bring", `{"handle":"`+handle+`"}`); err == nil || !strings.Contains(err.Error(), tc.want) || len(p.brought) != 0 {
			t.Errorf("%q: %v (brought %v), want %q", tc.state, err, p.brought, tc.want)
		}
	}
}

// A hand-over made is said in the error too, where nothing is then brought.
func TestAFailedBringSaysTheHandOverItMade(t *testing.T) {
	for name, p := range map[string]*fakePlaces{
		"not held":     {list: []workspace.DerivedChild{{ID: "aaaaaaaaaaaa", State: workspace.StateResting}}},
		"bring failed": {list: held("aaaaaaaaaaaa"), fail: errors.New("the branch would move")},
	} {
		c := &fakeClone{handle: "aaaaaaaaaaaa", place: true}
		_, err := call(t, context.Background(), p, c, "bring", `{"handle":"aaaaaaaaaaaa"}`)
		if err == nil || c.handedOver != 1 || !strings.HasPrefix(err.Error(), "[aaaaaaaaaaaa was idle with its place still open, so its own session returned first") {
			t.Errorf("%s: %v, handed over %d times", name, err, c.handedOver)
		}
	}
}

// derived answers the maker's list as it is, and [] for none.
func TestDerivedAnswersTheMakersList(t *testing.T) {
	for want, list := range map[string][]workspace.DerivedChild{
		`{"derived":[]}`: nil,
		`{"derived":[{"id":"aaaaaaaaaaaa","state":"held","held":[{"path":".","refs":[{"name":"refs/returned/heads/main","oid":"abc"}]}]}]}`: held("aaaaaaaaaaaa"),
	} {
		out, err := call(t, context.Background(), &fakePlaces{list: list}, nil, "derived", `{}`)
		if err != nil || out != want {
			t.Errorf("derived: %s, %v, want %s", out, err, want)
		}
	}
}

// The places are the creating agent's: a peer in a place of its own is refused both.
func TestAPeerInItsOwnPlaceIsRefused(t *testing.T) {
	ctx := extension.WithPlaceCell(context.Background(), &extension.PlaceCell{})
	p := &fakePlaces{list: held("aaaaaaaaaaaa")}
	for name, args := range map[string]string{"bring": `{"handle":"aaaaaaaaaaaa"}`, "derived": `{}`} {
		if out, err := call(t, ctx, p, nil, name, args); err == nil || !strings.Contains(err.Error(), "you work in a place of your own") || out != "" || len(p.brought) != 0 {
			t.Errorf("%s: %q, %v", name, out, err)
		}
	}
}

func claiming(name string, calls ...string) agenttool.Tool {
	return agenttool.NewFunc(name, "a peer tool", json.RawMessage(`{"type":"object"}`),
		func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Text("ran"), nil },
		agenttool.WithFacts(func(context.Context, json.RawMessage) (agenttool.Facts, error) {
			fc := []agenttool.FactCall{}
			for _, c := range calls {
				a, _ := json.Marshal(map[string]string{"subject": c})
				fc = append(fc, agenttool.FactCall{Args: a, Text: c})
			}
			return agenttool.Facts{Calls: fc}, nil
		}))
}

// The shipped rules allow bring and derived, and a user's deny or the absence of the built-in rules still holds.
func TestTheShippedRulesAllowBringAndDerived(t *testing.T) {
	if r := Rules(); !slices.Equal(r.Allow, []string{"bring", "derived"}) || len(r.Ask) != 0 || len(r.Deny) != 0 {
		t.Fatalf("rules %+v", r)
	}
	decide := func(s policy.Settings, tl agenttool.Tool) agentturn.ToolAction {
		x := New(nil)
		s.Shipped = append(s.Shipped, policy.Shipped{Name: x.Name, Rules: x.Policy, Owns: Tools})
		p, err := policy.Build(s)
		if err != nil {
			t.Fatal(err)
		}
		ms, err := factspolicy.Matchers([]agenttool.Tool{tl}, Tools, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		eng, err := agentpolicy.Build(p, ms)
		if err != nil {
			t.Fatal(err)
		}
		call := &openresponses.FunctionCall{Name: tl.Name(), Arguments: `{}`, CallID: "c"}
		v, err := eng.Would(context.Background(), agentturn.ToolCallInfo{Call: call, Args: json.RawMessage(`{}`), Batch: []*openresponses.FunctionCall{call}})
		if err != nil {
			t.Fatal(err)
		}
		return v.Action
	}
	defaults := policy.Settings{Builtin: true, Fallback: "ask"}
	for _, tl := range []agenttool.Tool{claiming("bring", "p1"), claiming("derived", "derived")} {
		if got := decide(defaults, tl); got != agentturn.Allow {
			t.Errorf("%s: %v, want allowed", tl.Name(), got)
		}
		if got := decide(policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Deny: []string{tl.Name()}}}, tl); got != agentturn.Block {
			t.Errorf("%s with a user's deny: %v", tl.Name(), got)
		}
		if got := decide(policy.Settings{Builtin: false, Fallback: "ask"}, tl); got != agentturn.Defer {
			t.Errorf("%s without builtin: %v, want asked", tl.Name(), got)
		}
	}
	// bring writes refs under a name that holds the handle alone and merges nothing; a
	// compound command that happens to name it is bash's to decide.
}

// The rules name the set's own tools by their names: a tool of the same name from an MCP
// server (mcp__x__bring) is not allowed by them, and asks.
func TestAnMCPToolOfTheSameNameIsNotAllowed(t *testing.T) {
	x := New(nil)
	p, err := policy.Build(policy.Settings{Builtin: true, Fallback: "ask", Shipped: []policy.Shipped{{Name: x.Name, Rules: x.Policy, Owns: Tools}}})
	if err != nil {
		t.Fatal(err)
	}
	tl := claiming("mcp__x__bring", "place:abc")
	ms, err := factspolicy.Matchers([]agenttool.Tool{tl}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := agentpolicy.Build(p, ms)
	if err != nil {
		t.Fatal(err)
	}
	call := &openresponses.FunctionCall{Name: tl.Name(), Arguments: `{}`, CallID: "c"}
	v, err := eng.Would(context.Background(), agentturn.ToolCallInfo{Call: call, Args: json.RawMessage(`{}`), Batch: []*openresponses.FunctionCall{call}})
	if err != nil || v.Action != agentturn.Defer {
		t.Errorf("verdict %v, %v: want it to ask", v.Action, err)
	}
}
