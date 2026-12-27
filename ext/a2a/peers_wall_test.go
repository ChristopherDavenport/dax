package a2a_test

// The executor's own check of a context ID (peer.serves), which holds whatever
// let the ID through: a created peer serves the conversations of its own name
// and generation and no other session of the record.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/extension"
)

func TestAPeerServesNoContextButItsOwn(t *testing.T) {
	create := func(name string) [2]string {
		return createCall(`{"name":"` + name + `","description":"d","instructions":"You are the ` + peerMarker + ` ` + name + `.","tools":["read"]}`)
	}
	model := &peerScript{calls: [][2]string{
		create("scout"), sendAgent("scout", "the older generation's words"), closeCall("scout"),
		create("scout"), sendAgent("scout", "its own words"),
		create("other"), sendAgent("other", "the other peer's words"),
	}}
	store := agentsession.NewMemoryStore()
	w := &daxa2a.Watch{}
	o := peerOptions(model, store, t.TempDir(), t.TempDir())
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub}.Watching(w))}
	s, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if _, err := driven(t, ctx, s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	// A child that is no peer's, as the memory pass has one.
	if _, err := s.Kit.StartChild(s.RunContext(ctx), memory.PassSpawnID); err != nil {
		t.Fatal(err)
	}
	linked := func(prefix string) string {
		ids := spawnIDsOf(t, s)
		i := slices.IndexFunc(ids, func(id string) bool { return strings.HasPrefix(id, prefix) })
		if i < 0 {
			t.Fatalf("the record links no %s, so the test proves nothing of it: %q", prefix, ids)
		}
		return ids[i]
	}
	mine, older, other := linked("peer_scoutG1_"), linked("peer_scout_"), linked("peer_other_")
	linked(memory.PassSpawnID)
	entries := func() int {
		t.Helper()
		sess, err := store.Open(ctx, s.ID())
		if err != nil {
			t.Fatal(err)
		}
		return len(sess.Entries())
	}
	requests := func() int {
		model.mu.Lock()
		defer model.mu.Unlock()
		return len(model.peerInstr)
	}
	wall := w.Wall("scout")
	for _, tc := range []struct{ name, id string }{
		{"another peer's", other},
		{"the older generation's", older},
		{"a generation there is none of", strings.Replace(mine, "G1", "G2", 1)},
		{"the memory pass's", memory.PassSpawnID},
		{"the main session's", s.ID()},
		{"a child session's id", agentsession.SpawnedSessionID(s.ID(), mine)},
		{"another peer's child session's id", agentsession.SpawnedSessionID(s.ID(), other)},
		{"made up", "0b5c7d0a-made-up"},
		{"empty", ""},
		{"its own in another case", strings.Replace(mine, "G1", "g1", 1)},
		{"its own in capitals", strings.ToUpper(mine)},
		{"its own after a space", " " + mine},
		{"its own before a space", mine + " "},
		{"its own before a newline", mine + "\n"},
		{"its own with a path", mine + "/../" + other},
		{"its own and more", mine + "_x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, asked := entries(), requests()
			if err := wall.Record(ctx, tc.id); !errors.Is(err, a2a.ErrTaskNotFound) {
				t.Errorf("record = %v, want no such task", err)
			}
			if got, err := wall.Load(ctx, tc.id); !errors.Is(err, a2a.ErrTaskNotFound) || got != nil {
				t.Errorf("load = %d items, %v, want no such task", len(got), err)
			}
			if who, ok, err := wall.Owner(ctx, tc.id); !errors.Is(err, a2a.ErrTaskNotFound) || ok || who != "" {
				t.Errorf("owner = %q, %v, %v, want no such task", who, ok, err)
			}
			if err := wall.Send(ctx, tc.id); err == nil {
				t.Error("the executor took a message in it")
			}
			if n := entries() - before; n != 0 {
				t.Errorf("%d entries were written to the session", n)
			}
			if n := requests() - asked; n != 0 {
				t.Errorf("a peer's model was asked %d times", n)
			}
		})
	}
	// Its own is there to be refused.
	if got, err := wall.Load(ctx, mine); err != nil || len(got) == 0 {
		t.Errorf("its own conversation = %d items, %v", len(got), err)
	}
	if who, ok, err := wall.Owner(ctx, mine); err != nil || !ok || who == "" {
		t.Errorf("its own conversation's owner = %q, %v, %v", who, ok, err)
	}
	if err := wall.Record(ctx, mine); err != nil {
		t.Errorf("record of its own = %v", err)
	}
	if err := wall.Send(ctx, mine); err != nil {
		t.Errorf("a message in its own = %v", err)
	}
}
