package dax

import "testing"

// A session with no catalogue has a sub-agent default when the user
// set subagent_model, even to the main model, or the provider has one
// of its own; only the bare fall-back to the main model means none.
func TestTheSubagentDefaultIsWhatTheUserSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, main, sub, source, want string
	}{
		{"set in a file to the main model", "qwen3.5:9b", "qwen3.5:9b", "/home/u/.config/dax/local.json", "qwen3.5:9b"},
		{"set by flag to the main model", "m", "m", "flag", "m"},
		{"set to another model", "opus", "haiku", "/home/u/.config/dax/config.json", "haiku"},
		{"the provider's own", "glm", "glm-flash", "default", "glm-flash"},
		{"none: the main model's name only", "m", "m", "default", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := subagentDefault(tc.main, tc.sub, tc.source); got != tc.want {
				t.Errorf("subagentDefault(%q, %q, %q) = %q, want %q", tc.main, tc.sub, tc.source, got, tc.want)
			}
		})
	}
}
