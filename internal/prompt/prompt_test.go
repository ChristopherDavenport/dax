package prompt

import (
	"strings"
	"testing"
)

func TestBuild(t *testing.T) {
	for _, tc := range []struct {
		name  string
		who   string
		place string
		extra []string
		want  []string
		not   []string
		// ends is what the prompt finishes with.
		ends string
	}{
		{
			name: "the role line alone",
			want: []string{"You are dax, a coding agent", "Keep replies short", "Current working directory: /p"},
			ends: "Current working directory: /p",
		},
		{
			name:  "the user's instructions",
			extra: []string{"  Use tabs.\n"},
			want:  []string{"Use tabs.\n\nCurrent working directory: /p"},
			ends:  "Current working directory: /p",
		},
		{
			name:  "the extensions' instructions in order, then the user's, empties left out",
			extra: []string{"Prefer glob.", "", "  ", "Use deploy to ship.", "Use tabs."},
			want:  []string{"found.\n\nPrefer glob.\n\nUse deploy to ship.\n\nUse tabs.\n\nCurrent working directory: /p"},
			ends:  "Current working directory: /p",
		},
		{
			name: "a program built on dax names itself",
			who:  "acme",
			want: []string{"You are acme, a coding agent"},
			not:  []string{"You are dax"},
			ends: "Current working directory: /p",
		},
		{
			name:  "the place follows the working directory as its own paragraph",
			place: "Isolation: none\nNetwork: host",
			extra: []string{"Use tabs."},
			want:  []string{"Use tabs.\n\nCurrent working directory: /p\n\nIsolation: none\nNetwork: host"},
			ends:  "Isolation: none\nNetwork: host",
		},
		{
			name:  "a place with its surrounding space is trimmed, and an empty one is left out",
			place: "\n  Network: host \n",
			want:  []string{"Current working directory: /p\n\nNetwork: host"},
			ends:  "Network: host",
		},
		{
			name:  "a blank place is left out",
			place: "  \n ",
			ends:  "Current working directory: /p",
			not:   []string{"\n\n\n"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Build(tc.who, "/p", tc.place, tc.extra...)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("prompt lacks %q:\n%s", w, got)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(got, n) {
					t.Errorf("prompt carries %q:\n%s", n, got)
				}
			}
			if !strings.HasSuffix(got, tc.ends) {
				t.Errorf("prompt does not end with %q:\n%s", tc.ends, got)
			}
			if strings.Contains(got, "\n\n\n") {
				t.Errorf("an empty part left a gap:\n%q", got)
			}
		})
	}
}
