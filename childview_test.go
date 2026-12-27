package dax

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/remote"
	"github.com/ChristopherDavenport/agentturn/front/control"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/internal/authn"
	"github.com/ChristopherDavenport/dax/policy"
)

func TestChildLabel(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		link view.Link
		want string
	}{
		{"a created peer", view.Link{SpawnID: daxa2a.SpawnIDGen("scout", 0, "main")}, "scout · main"},
		{"a conversation dax chose the context of", view.Link{SpawnID: "peer_scout_c0123456789abcdef"}, "scout · c0123456789abcdef"},
		{"another conversation", view.Link{SpawnID: daxa2a.SpawnIDGen("code-review", 0, "round-2")}, "code-review · round-2"},
		{"a second peer of the name", view.Link{SpawnID: daxa2a.SpawnIDGen("scout", 1, "main")}, "scout (2) · main"},
		{"the memory pass", view.Link{SpawnID: memory.PassSpawnID}, "memory pass"},
		{"a call's child", view.Link{CallID: "call_1"}, ""},
		{"a remote peer", view.Link{URL: "http://localhost:9000", CallID: "call_1"}, ""},
		{"another spawn ID", view.Link{SpawnID: "peer_Scout_main"}, ""},
		{"nothing", view.Link{}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := childLabel(c.link); got != c.want {
				t.Errorf("childLabel(%+v) = %q, want %q", c.link, got, c.want)
			}
		})
	}
}

// The attached view's record follows a child's session over the wire,
// and the served session's under the empty ID.
func TestAnAttachedViewFollowsAChildsSession(t *testing.T) {
	t.Parallel()
	s := startServe(t, &steps{parent: askPeer("look")}, policy.Rules{})
	r := s.attach()
	r.type_("go\r")
	r.waitOutput("all done")
	r.quit()

	hc, err := authn.Client(http.DefaultClient, s.url, s.token)
	if err != nil {
		t.Fatal(err)
	}
	ctl, err := control.Dial(t.Context(), s.url+controlPrefix, control.WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	store, err := remote.Dial(s.url+storePrefix, remote.WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	rec := &remoteRecord{store: store, controls: &remoteControls{c: ctl}}
	served := s.rig.sess.ID()
	held, err := json.Marshal(s.rig.sess.State().Transcript)
	if err != nil {
		t.Fatal(err)
	}
	child := agentsession.SpawnedSessionID(served, contextIn(t, string(held)))
	for _, c := range []struct{ name, id, want string }{
		{"the served session", "", served},
		{"a child", child, child},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), patience)
			defer cancel()
			for ch, err := range rec.FollowSession(ctx, c.id, "") {
				if err != nil {
					t.Fatal(err)
				}
				if ch.Kind != agentsession.Snapshot {
					t.Fatalf("first change is %v, want a snapshot", ch.Kind)
				}
				if got := ch.Session.Header().ID; got != c.want {
					t.Errorf("followed %q, want %q", got, c.want)
				}
				if len(ch.Session.Entries()) == 0 {
					t.Error("the snapshot holds no entries")
				}
				return
			}
			t.Fatal("the follow yielded nothing")
		})
	}
}
