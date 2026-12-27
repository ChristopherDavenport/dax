package a2a_test

import (
	"strings"
	"testing"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

func TestParseSpawnID(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, id, peer, conversation string
		generation                   int
		ok                           bool
	}{
		{"round trip", daxa2a.SpawnIDGen("scout", 0, "main"), "scout", "main", 0, true},
		{"generation 0 is the plain form", "peer_scout_main", "scout", "main", 0, true},
		{"hyphens and digits", daxa2a.SpawnIDGen("code-review", 0, "r2"), "code-review", "r2", 0, true},
		{"a later generation", daxa2a.SpawnIDGen("scout", 2, "main"), "scout", "main", 2, true},
		{"a later generation, pinned", "peer_scoutG12_r2", "scout", "r2", 12, true},
		{"generation 0 never has a G", "peer_scoutG0_main", "", "", 0, false},
		{"leading zero", "peer_scoutG01_main", "", "", 0, false},
		{"negative", "peer_scoutG-1_main", "", "", 0, false},
		{"not a number", "peer_scoutGx_main", "", "", 0, false},
		{"empty generation", "peer_scoutG_main", "", "", 0, false},
		{"two generations", "peer_scoutG1G2_main", "", "", 0, false},
		{"capital G in the label", "peer_scout_maG1", "", "", 0, false},
		{"no prefix", "scout_main", "", "", 0, false},
		{"another child", "dax-memory-pass", "", "", 0, false},
		{"no conversation", "peer_scout", "", "", 0, false},
		{"empty conversation", "peer_scout_", "", "", 0, false},
		{"empty peer", "peer__main", "", "", 0, false},
		{"empty peer with generation", "peer_G1_main", "", "", 0, false},
		{"an underscore too many", "peer_scout_main_x", "", "", 0, false},
		{"capitals", "peer_Scout_main", "", "", 0, false},
		{"a digit first", "peer_1scout_main", "", "", 0, false},
		{"too long", "peer_" + strings.Repeat("a", 33) + "_main", "", "", 0, false},
		{"empty", "", "", "", 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			peer, generation, conversation, ok := daxa2a.ParseSpawnID(c.id)
			if peer != c.peer || generation != c.generation || conversation != c.conversation || ok != c.ok {
				t.Errorf("ParseSpawnID(%q) = %q, %d, %q, %v, want %q, %d, %q, %v", c.id, peer, generation, conversation, ok, c.peer, c.generation, c.conversation, c.ok)
			}
		})
	}
	if got := daxa2a.SpawnIDGen("scout", 0, "main"); got != "peer_scout_main" {
		t.Errorf("SpawnID = %q, want peer_scout_main", got)
	}
	if got := daxa2a.SpawnIDGen("scout", 0, "main"); got != "peer_scout_main" {
		t.Errorf("SpawnIDGen 0 = %q, want peer_scout_main", got)
	}
	if got := daxa2a.SpawnIDGen("scout", 1, "main"); got != "peer_scoutG1_main" {
		t.Errorf("SpawnIDGen 1 = %q, want peer_scoutG1_main", got)
	}
}
