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

func step(t *testing.T, c *fakeClone) func(context.Context, string, json.RawMessage) (string, error) {
	t.Helper()
	r := NewRegistry()
	files := &tool.Files{}
	if c != nil {
		r.Add(files, c.handle, c)
	}
	return New(r).BeforeCall(extension.ToolEnv{Files: files})
}

// The step before bring hands over an idle peer that still has its place, and says so;
// a peer in the middle of a run is not handed over and the call is refused; a handle no
// clone has, a peer with no place and any other tool pass untouched.
func TestTheStepBeforeBring(t *testing.T) {
	args := json.RawMessage(`{"handle":"p1"}`)
	idle := &fakeClone{handle: "p1", place: true}
	note, err := step(t, idle)(context.Background(), "bring", args)
	if err != nil || idle.handedOver != 1 || !strings.Contains(note, "p1 was idle with its place still open, so its own session returned first") {
		t.Errorf("an idle peer: %q, %v, handed over %d times", note, err, idle.handedOver)
	}
	busy := &fakeClone{handle: "p1", place: true, busy: true}
	if _, err := step(t, busy)(context.Background(), "bring", args); err == nil || err.Error() != "the peer is still working; wait for its answer" || busy.handedOver != 0 {
		t.Errorf("a working peer: %v, handed over %d times", err, busy.handedOver)
	}
	failing := &fakeClone{handle: "p1", place: true, err: errors.New("the return failed")}
	if _, err := step(t, failing)(context.Background(), "bring", args); err == nil || !strings.Contains(err.Error(), "the return failed") {
		t.Errorf("a failed hand-over: %v", err)
	}
	for _, tc := range []struct {
		name string
		c    *fakeClone
		tool string
		args string
	}{
		{"no place", &fakeClone{handle: "p1"}, "bring", `{"handle":"p1"}`},
		{"another handle", &fakeClone{handle: "p2", place: true}, "bring", `{"handle":"p1"}`},
		{"another tool", &fakeClone{handle: "p1", place: true}, "derived", `{}`},
		{"no clone", nil, "bring", `{"handle":"p1"}`},
	} {
		note, err := step(t, tc.c)(context.Background(), tc.tool, json.RawMessage(tc.args))
		if note != "" || err != nil || (tc.c != nil && tc.c.handedOver != 0) {
			t.Errorf("%s: %q, %v", tc.name, note, err)
		}
	}
}

// A peer that has moved on to another place is still registered under its earlier one
// only by mistake or in the instant of the move: bring of that handle leaves it alone.
func TestBringOfAPeersEarlierPlaceDoesNotHandOverItsPresentOne(t *testing.T) {
	c := &fakeClone{handle: "p2", place: true, busy: true}
	r := NewRegistry()
	files := &tool.Files{}
	r.Add(files, "p1", c)
	note, err := New(r).BeforeCall(extension.ToolEnv{Files: files})(context.Background(), "bring", json.RawMessage(`{"handle":"p1"}`))
	if note != "" || err != nil || c.handedOver != 0 {
		t.Errorf("bring p1: %q, %v, handed over %d times", note, err, c.handedOver)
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

// The shipped rules allow bring and derived on their claims (the place, and peer:bring:<handle>
// or peer:derived), and a user's deny or the absence of the built-in rules still holds.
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
	for _, tl := range []agenttool.Tool{claiming("bring", "place:abc", "peer:bring:p1"), claiming("derived", "place:abc", "peer:derived")} {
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
