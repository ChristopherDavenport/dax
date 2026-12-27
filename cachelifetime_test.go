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
	t.Parallel()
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

// Instruction refresh holds one lifetime for the session, so it takes
// the shortest of the models /model may switch the main conversation
// to: every catalogue entry's and the start model's.
func TestInstructionRefreshTakesTheShortestLifetime(t *testing.T) {
	t.Parallel()
	cli := config.ModelSettings{Connection: config.Connection{Provider: "claude-cli"}, Model: "opus"}
	for _, tc := range []struct {
		name   string
		models map[string]config.ModelSettings
		want   time.Duration
	}{
		{"claude-cli only", map[string]config.ModelSettings{"opus": cli, "haiku": {Connection: config.Connection{Provider: "claude-cli"}, Model: "haiku"}}, time.Hour},
		{"one entry elsewhere", map[string]config.ModelSettings{"opus": cli, "fast": {Connection: config.Connection{Provider: "openrouter"}, Model: "z-ai/glm-5.3-flash"}}, 5 * time.Minute},
		{"no catalogue", nil, time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := config.Settings{Provider: "claude-cli", Models: tc.models}
			if got := shortestLifetime(s, "opus"); got != tc.want {
				t.Errorf("lifetime %v, want %v", got, tc.want)
			}
		})
	}
}

// The status line counts the cache down by the connection serving the
// live model, so a switch to another provider's entry follows it: an
// anthropic entry shows its cache_ttl, a claude-cli or openrouter one
// hides the segment.
func TestTheStatusLinesCacheFollowsTheLiveModel(t *testing.T) {
	t.Parallel()
	s := config.Settings{Provider: "claude-cli", Models: map[string]config.ModelSettings{
		"opus":   {Connection: config.Connection{Provider: "claude-cli"}, Model: "opus"},
		"sonnet": {Connection: config.Connection{Provider: "anthropic", CacheTTL: "5m"}, Model: "claude-sonnet-5"},
		"fast":   {Connection: config.Connection{Provider: "openrouter"}, Model: "z-ai/glm-5.3-flash"},
	}}
	ttl := liveCacheTTL(frontInfo{Provider: s.Provider, Connection: connectionOf(s)})
	for _, tc := range []struct {
		model string
		want  time.Duration
	}{
		{"opus", 0},
		{"claude-sonnet-5", 5 * time.Minute},
		{"z-ai/glm-5.3-flash", 0},
	} {
		if got := ttl(tc.model); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.model, got, tc.want)
		}
	}
}
