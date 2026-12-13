package executor

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentworkspace/mcpworkspace/wire"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// attachFake is an executor that answers the handshake with attach under
// CapabilityKey, as a box host does, and serves one plain tool, read.
func attachFake(t *testing.T, attach json.RawMessage) *sdk.Server {
	t.Helper()
	c := capability{
		Version:    CapabilityVersion,
		Descriptor: capabilityDescriptor{Kind: "container", Ref: "box", Root: "/work"},
		Extensions: []string{"acme"},
		Tools:      []capabilityTool{{Name: "read", Extension: "acme"}},
		Files:      &capabilityFiles{URITemplate: wire.FilesURITemplate},
		Attach:     attach,
	}
	return fake(t, map[string]any{CapabilityKey: c}, false, plain("read"))
}

// clientAttach is the attach the client sent on the nth connection's
// initialize, as the server read it; nil when it sent none.
func clientAttach(t *testing.T, b *pipeBox, n int) json.RawMessage {
	t.Helper()
	b.mu.Lock()
	if n >= len(b.links) {
		b.mu.Unlock()
		t.Fatalf("connection %d was never made", n)
	}
	ss := b.links[n].ss
	b.mu.Unlock()
	init := ss.InitializeParams()
	if init == nil || init.Capabilities == nil {
		t.Fatalf("connection %d: no initialize capabilities", n)
	}
	raw, err := json.Marshal(init.Capabilities.Experimental[CapabilityKey])
	if err != nil {
		t.Fatal(err)
	}
	var cc clientCapability
	if err := json.Unmarshal(raw, &cc); err != nil {
		t.Fatalf("connection %d: %s: %v", n, raw, err)
	}
	return cc.Attach
}

// The executor's attach is the Remote's Attach, and every connection
// after the first sends it back, so the box host relays the session to
// the same box; the first connection sends none, and an executor that
// answers none is redialed with none.
func TestAnExecutorsAttachIsKeptAndSentOnEveryRedial(t *testing.T) {
	for _, tc := range []struct {
		name   string
		attach json.RawMessage
	}{
		{"an attach", json.RawMessage(`{"box":"dax-p-1234-abcd1234","token":"t"}`)},
		{"no attach", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			b := &pipeBox{t: t, srvs: []connector{attachFake(t, tc.attach)}}
			r, err := Dial(ctx, b.dial, ConnectOptions{Name: "dax", Version: "test"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { r.Close() })
			if got := r.Attach(); string(got) != string(tc.attach) || (got == nil) != (tc.attach == nil) {
				t.Errorf("Attach() = %s, want %s", got, tc.attach)
			}
			if got := clientAttach(t, b, 0); got != nil {
				t.Errorf("the first connection sent attach %s, want none", got)
			}

			b.cut(0)
			waitLost(t, r)
			if _, err := r.Call(ctx, Call{Tool: "read", Call: agenttool.Call{ID: "r", Args: json.RawMessage(`{}`)}}); err != nil {
				t.Fatalf("after the redial: %v", err)
			}
			if n := b.dialed(); n != 2 {
				t.Fatalf("%d dials, want 2", n)
			}
			if got := clientAttach(t, b, 1); string(got) != string(tc.attach) || (got == nil) != (tc.attach == nil) {
				t.Errorf("the redial sent attach %s, want %s", got, tc.attach)
			}
		})
	}
}

// Once NoRedial is set, a lost connection is not dialed again: the
// request fails as unreachable and no second dial is made. Without it,
// the same loss is dialed again and the request goes on.
func TestAfterNoRedialALostConnectionIsNotDialedAgain(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noRedial bool
		dials    int
		wantErr  bool
	}{
		{"without NoRedial, the loss is dialed again", false, 2, false},
		{"after NoRedial, it is not", true, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			b := &pipeBox{t: t, srvs: []connector{attachFake(t, nil)}}
			r, err := Dial(ctx, b.dial, ConnectOptions{Name: "dax", Version: "test"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { r.Close() })
			if tc.noRedial {
				r.NoRedial()
			}
			b.cut(0)
			waitLost(t, r)
			_, err = r.Call(ctx, Call{Tool: "read", Call: agenttool.Call{ID: "r", Args: json.RawMessage(`{}`)}})
			switch {
			case tc.wantErr && !errors.Is(err, ErrUnreachable):
				t.Errorf("err = %v, want it unreachable", err)
			case !tc.wantErr && err != nil:
				t.Errorf("after the redial: %v", err)
			}
			if n := b.dialed(); n != tc.dials {
				t.Errorf("%d dials, want %d", n, tc.dials)
			}
		})
	}
}
