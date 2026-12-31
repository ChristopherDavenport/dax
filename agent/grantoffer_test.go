package agent

import (
	"context"
	"encoding/json"
	"testing"
)

// What a grant may cover is decided with no session: the servers' identities
// and the grants file's path are all it takes.
func TestAnOfferTakesNoSession(t *testing.T) {
	t.Parallel()
	ids := &serverIDs{}
	for name, id := range coverServers() {
		ids.set(name, id)
	}
	for _, c := range coverCases {
		if got, want := ids.owner(c.rule), wantOwner(c.state, c.server); got != want {
			t.Errorf("%s names %+v, want %+v", c.rule, got, want)
		}
		if got := canKeep(c.rule, ids.owner, "grants.json"); got != c.keep {
			t.Errorf("%s can be kept %v, want %v", c.rule, got, c.keep)
		}
		if canKeep(c.rule, ids.owner, "") {
			t.Errorf("%s can be kept in no file", c.rule)
		}
	}
	for _, c := range offerCases {
		var fn func(context.Context, string, json.RawMessage) string
		if c.words != nil {
			fn = func(context.Context, string, json.RawMessage) string { return c.words() }
		}
		args := json.RawMessage(`{"command":"echo hi"}`)
		if got, want := offerGrant(t.Context(), fn, "bash", args, ids.owner, "grants.json"), (GrantOffer{Rule: c.offered, Saved: c.saved}); got != want {
			t.Errorf("%s: offered %+v, want %+v", c.name, got, want)
		}
		if got, want := offerGrant(t.Context(), fn, "bash", args, ids.owner, ""), (GrantOffer{Rule: c.offered}); got != want {
			t.Errorf("%s, no grants file: offered %+v, want %+v", c.name, got, want)
		}
	}
	ids.remove("mine")
	if got := ids.owner("mcp__mine__ping"); got.state != serverAbsent {
		t.Errorf("a removed server: %+v", got)
	}
}
