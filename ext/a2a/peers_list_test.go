//go:build oldroute

package a2a_test

// peers stays short with many peers.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// holding is peerScript, but a peer whose instructions say SLOW-PEER
// answers once release is closed.
type holding struct {
	*peerScript
	release chan struct{}
}

func (h holding) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(fmt.Sprint(req.Instructions), "SLOW-PEER") {
		select {
		case <-h.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return h.peerScript.CreateStream(ctx, req, sink)
}

// peers lists the created peers that are working, then the other created
// ones, the most recently used first and at most 20, and counts the rest; a
// name lists one peer in full. A configured agent is no peer of the list.
func TestPeersStaysShortWithManyPeers(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	up := serve(t, echoing{})
	opts := func(model openresponses.Streamer) agent.Options {
		o := peerOptions(model, store, dir, userDir)
		o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{daxa2a.CreateTool, daxa2a.SendTool, "peer(painter)"}}}
		o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})}
		return o
	}
	first, err := agent.New(t.Context(), opts(&peerScript{}))
	if err != nil {
		t.Fatal(err)
	}
	if end, err := driven(t, ctx, first, agent.Rules{}, openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		first.Close()
		t.Fatalf("the first session's run: %+v, %v", end, err)
	}
	for i := range 30 {
		def := daxa2a.Definition{Name: fmt.Sprintf("p%02d", i), Description: "works", Instructions: "You are the " + peerMarker + " p.", ResolvedModel: "scripted"}
		if _, err := first.Recorder().Annotate(ctx, daxa2a.PeerNS, def); err != nil {
			first.Close()
			t.Fatal(err)
		}
	}
	slow := daxa2a.Definition{Name: "slow", Description: "works slowly", Instructions: "You are the " + peerMarker + " SLOW-PEER.", ResolvedModel: "scripted"}
	if _, err := first.Recorder().Annotate(ctx, daxa2a.PeerNS, slow); err != nil {
		first.Close()
		t.Fatal(err)
	}
	mainID := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// The first session named the peers in the order p00 to p29, and slow.

	release := make(chan struct{})
	model := holding{release: release, peerScript: &peerScript{calls: [][2]string{
		{daxa2a.SendTool, `{"peer":"p05","input":"a"}`},
		{daxa2a.SendTool, `{"peer":"p02","input":"b"}`},
		{daxa2a.SendTool, `{"peer":"slow","input":"c"}`},
		{daxa2a.ListTool, `{}`},
		{daxa2a.ListTool, `{"name":"p29"}`},
		{daxa2a.ListTool, `{"name":"nobody"}`},
	}}}
	o := opts(model)
	o.Streamer = waiting{Streamer: model, but: "slow"}
	resumed, err := agent.Resume(t.Context(), o, mainID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	// The slow peer answers once the script has looked at the listing.
	go func() {
		for ctx.Err() == nil {
			if strings.Contains(strings.Join(transcriptOutputs(resumed), "\n"), `no peer named "nobody"`) {
				free()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	end, err := driven(t, ctx, resumed, agent.Rules{}, openresponses.UserText("go on"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the resumed session's run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 6 {
		t.Fatalf("outputs %q", out)
	}
	listing := out[3]
	t.Logf("peers: %s", listing)
	if !strings.HasPrefix(listing, "31 peers.") {
		t.Errorf("peers starts %.40q, want 31 peers", listing)
	}
	var names []string
	for _, line := range strings.Split(listing, "\n") {
		if strings.HasSuffix(line, ": created, in this session") || strings.Contains(line, ": configured") || strings.Contains(line, "painter: ") {
			names = append(names, strings.SplitN(line, ":", 2)[0])
		}
	}
	// The one working, the two used (the later first), then the others from
	// the latest definition; 20 of the created idle ones.
	want := []string{"slow", "p02", "p05"}
	for i := 29; len(want) < 1+20; i-- {
		want = append(want, fmt.Sprintf("p%02d", i))
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("listed %v, want %v", names, want)
	}
	if !strings.Contains(listing, "working since") {
		t.Errorf("peers = %.200q, want slow working", listing)
	}
	if !strings.Contains(listing, "\n10 more created peers, not working and used less recently, are not listed: peers with a name lists one in full.") {
		t.Errorf("peers lacks the line counting the rest of the 10")
	}
	if !strings.HasPrefix(out[4], "p29: created, in this session") || strings.Contains(out[4], "p28") {
		t.Errorf("peers naming p29 = %q, want that peer alone", out[4])
	}
	if !strings.Contains(out[5], `no peer named "nobody"`) {
		t.Errorf("peers naming nobody = %q", out[5])
	}
}
