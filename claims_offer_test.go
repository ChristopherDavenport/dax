package dax

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/dax/extension"
)

func names(exts []extension.Extension) []string {
	var out []string
	for _, e := range exts {
		out = append(out, e.Name)
	}
	return out
}

// The claim-only extensions of check, peer, service and language are in an
// executor session (a box, an executor, a URL, ssh) whatever it serves: what it
// serves is read when the session binds its tools. A plain local session has
// none of them, and its list is what it was before: language only when turned on.
func TestTheClaimExtensionsFollowTheExecutorNotTheMode(t *testing.T) {
	local := []string{"dax-coding", "dax-agents", "dax-skills", "dax-memory", "dax-a2a", "dax-plan", "dax-toolsearch", "dax-tasks", "dax-box"}
	for _, tc := range []struct {
		name string
		c    choice
		want []string
	}{
		{"local", choice{}, []string{"dax-coding", "dax-a2a", "dax-plan", "dax-toolsearch", "dax-tasks", "dax-box"}},
		{"local, everything", choice{Agents: true, Skills: true, MemoryDir: "m"}, local},
		{"local, language on", choice{LanguageServers: []string{"go"}}, []string{"dax-coding", "dax-a2a", "dax-plan", "dax-toolsearch", "dax-tasks", "dax-box", "dax-language"}},
		{"executor", choice{ExecutorSession: true}, []string{"dax-coding", "dax-a2a", "dax-plan", "dax-toolsearch", "dax-tasks", "dax-box", "dax-peer", "dax-check", "dax-service"}},
		{"executor, language on", choice{ExecutorSession: true, LanguageServers: []string{"go"}}, []string{"dax-coding", "dax-a2a", "dax-plan", "dax-toolsearch", "dax-tasks", "dax-box", "dax-peer", "dax-check", "dax-service", "dax-language"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p program
			exts, err := p.selected(tc.c)
			if err != nil {
				t.Fatal(err)
			}
			if got := names(exts); !slices.Equal(got, tc.want) {
				t.Errorf("extensions %v, want %v", got, tc.want)
			}
			for _, e := range exts {
				switch e.Name {
				case "dax-language":
					if (e.Tools == nil) != tc.c.ExecutorSession {
						t.Errorf("dax-language builds tools: %v in an executor session %v", e.Tools != nil, tc.c.ExecutorSession)
					}
				case "dax-check", "dax-service":
					if !e.InstructWhenBound {
						t.Errorf("%s gives its instructions unconditionally", e.Name)
					}
				}
			}
		})
	}
}
