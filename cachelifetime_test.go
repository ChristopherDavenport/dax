package dax

import (
	"testing"
	"time"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// An A2A caller's conversation is judged warm by the cache lifetime of
// the connection that runs its model: the catalogue entry's, by model
// id, else the session's own provider's.
func TestCacheLifetimeOfFollowsTheEntrysConnection(t *testing.T) {
	s := config.Settings{Provider: "openai", Models: map[string]config.ModelSettings{
		"haiku": {Connection: config.Connection{Provider: "claude-cli"}, Model: "claude-haiku"},
		"short": {Connection: config.Connection{Provider: "anthropic", CacheTTL: "5m"}, Model: "claude-short"},
	}}
	lifetime := cacheLifetimeOf(s)
	for _, tc := range []struct {
		model string
		want  time.Duration
	}{
		{"claude-haiku", time.Hour},
		{"claude-short", 5 * time.Minute},
		{"gpt-x", 5 * time.Minute},
	} {
		if got := lifetime(tc.model); got != tc.want {
			t.Errorf("%s: lifetime %v, want %v", tc.model, got, tc.want)
		}
	}
}
