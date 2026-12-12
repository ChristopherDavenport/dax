package provider

import (
	"testing"
	"time"
)

func TestCacheLifetime(t *testing.T) {
	for _, c := range []struct {
		provider, ttl, model string
		want                 time.Duration
	}{
		{"anthropic", "", "claude-sonnet-4-5", time.Hour},
		{"anthropic", "1h", "claude-sonnet-4-5", time.Hour},
		{"anthropic", "5m", "claude-sonnet-4-5", 5 * time.Minute},
		{"vertex", "", "claude-sonnet-4-5", time.Hour},
		{"vertex", "5m", "claude-sonnet-4-5", 5 * time.Minute},
		{"vertex", "1h", "gemini-2.5-pro", 5 * time.Minute},
		{"claude-cli", "", "sonnet", time.Hour},
		{"claude-cli", "5m", "sonnet", time.Hour},
		{"openai", "", "gpt-5", 5 * time.Minute},
		{"openrouter", "1h", "anthropic/claude-sonnet-4.5", 5 * time.Minute},
		{"gemini", "", "gemini-2.5-pro", 5 * time.Minute},
		{"ollama", "", "qwen3:8b", 5 * time.Minute},
		{"openresponses", "", "m", 5 * time.Minute},
	} {
		if got := CacheLifetime(c.provider, c.ttl, c.model); got != c.want {
			t.Errorf("CacheLifetime(%q, %q, %q) = %v, want %v", c.provider, c.ttl, c.model, got, c.want)
		}
	}
}
