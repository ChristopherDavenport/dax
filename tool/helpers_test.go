package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// sentinel is the prefix of the subject a call is decided on when no
// rule names it, as the library's analysis writes it. The tests here
// read that shape of the subject; the library names it unexported.
const sentinel = "$(...) "

// call runs one tool with raw arguments and returns the text the model
// would see.
func call(ctx context.Context, t agenttool.Tool, args string) (string, error) {
	res, err := t.Execute(ctx, agenttool.Call{ID: "call_1", Args: json.RawMessage(args)})
	if err != nil {
		return "", err
	}
	return Text(res), nil
}

// newWS opens dir as a local workspace for the test, its processes
// started with this machine's environment less its credentials, and
// returns the tools' view of it.
func newWS(t testing.TB, dir string) *Files {
	t.Helper()
	ws, err := workspace.NewLocal(dir, DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return NewFiles(ws)
}

// isStale reports whether err is the library's refusal of a call whose
// stamp no longer holds: what it touches, or the command, changed since
// it was allowed. The library's two errors are unexported; both end in
// "ask again", which is what the tests check.
func isStale(err error) bool {
	return err != nil && strings.Contains(err.Error(), "ask again")
}

// paths are the path arguments of a claim's calls, each with its tool
// when it names one.
func paths(calls []agenttool.FactCall) []string {
	var out []string
	for _, c := range calls {
		var m map[string]string
		_ = json.Unmarshal(c.Args, &m)
		p := m["path"]
		if p == "" {
			p = m["command"]
		}
		if c.Tool != "" {
			p = c.Tool + ":" + p
		}
		out = append(out, p)
	}
	return out
}

// asks reports whether a claim's calls hold a subject no rule names: a
// sentinel path, or a call of a tool no rule names.
func asks(calls []agenttool.FactCall) bool {
	for _, p := range paths(calls) {
		if strings.HasPrefix(p, sentinel) || strings.HasPrefix(p, LinksUnknown+":") {
			return true
		}
	}
	return false
}

// factsOf is the facts claim of the tool t on args.
func factsOf(t *testing.T, tl agenttool.Tool, args string) agenttool.Facts {
	t.Helper()
	f, ok := tl.(agenttool.Factual)
	if !ok {
		t.Fatalf("%s makes no facts claim", tl.Name())
	}
	got, err := f.Facts(context.Background(), json.RawMessage(args))
	if err != nil {
		t.Fatalf("facts of %s: %v", args, err)
	}
	return got
}
