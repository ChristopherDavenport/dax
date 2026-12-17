package a2a_test

import (
	"strings"
	"testing"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

func TestParseSpawnID(t *testing.T) {
	for _, c := range []struct {
		name, id, peer, conversation string
		ok                           bool
	}{
		{"round trip", daxa2a.SpawnID("scout", "main"), "scout", "main", true},
		{"hyphens and digits", daxa2a.SpawnID("code-review", "r2"), "code-review", "r2", true},
		{"no prefix", "scout_main", "", "", false},
		{"another child", "dax-memory-pass", "", "", false},
		{"no conversation", "peer_scout", "", "", false},
		{"empty conversation", "peer_scout_", "", "", false},
		{"empty peer", "peer__main", "", "", false},
		{"an underscore too many", "peer_scout_main_x", "", "", false},
		{"capitals", "peer_Scout_main", "", "", false},
		{"a digit first", "peer_1scout_main", "", "", false},
		{"too long", "peer_" + strings.Repeat("a", 33) + "_main", "", "", false},
		{"empty", "", "", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			peer, conversation, ok := daxa2a.ParseSpawnID(c.id)
			if peer != c.peer || conversation != c.conversation || ok != c.ok {
				t.Errorf("ParseSpawnID(%q) = %q, %q, %v, want %q, %q, %v", c.id, peer, conversation, ok, c.peer, c.conversation, c.ok)
			}
		})
	}
}
