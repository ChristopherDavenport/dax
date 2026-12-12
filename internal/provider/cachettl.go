package provider

import (
	"strings"
	"time"
)

// CacheLifetime is how long the provider keeps the main conversation's
// prompt cache warm after its last request for model: what the
// instructions are held for under instruction_refresh when_cold.
//
//   - anthropic: cache_ttl ([MainCacheTTL]), an hour unless it says 5m.
//   - vertex: the same for its claude- models; five minutes for any
//     other.
//   - claude-cli: an hour, the lifetime the claude CLI writes its cache
//     with, as its recorded usage shows.
//   - every other provider: five minutes. None promises a window
//     (OpenAI's automatic cache is kept five to ten minutes, as load
//     allows), and holding the instructions for less than the cache
//     lives costs at most one fresh render.
func CacheLifetime(provider, cacheTTL, model string) time.Duration {
	claude := func() time.Duration {
		if MainCacheTTL(cacheTTL) == "5m" {
			return 5 * time.Minute
		}
		return time.Hour
	}
	switch provider {
	case "anthropic":
		return claude()
	case "vertex":
		if strings.HasPrefix(model, "claude-") {
			return claude()
		}
	case "claude-cli":
		return time.Hour
	}
	return 5 * time.Minute
}
