package config

import (
	"strings"
	"testing"
)

func TestShadowIsTheUsersAndWhole(t *testing.T) {
	const user, project = "/home/u/.config/dax/config.json", "/work/proj/.dax/config.json"
	whole := `{"shadow": {"quick": "small", "reason": "big", "max_tokens": 1000}}`
	for _, tc := range []struct{ json, path, want string }{
		{whole, project, "shadow: a project file may only tighten"},
		{`{"shadow": {}}`, project, "shadow"},
		{`{"shadow": {}}`, user, "shadow.quick is required"},
		{`{"shadow": {"quick": "small", "max_tokens": 1000}}`, user, "shadow.reason is required"},
		{`{"shadow": {"quick": "small", "reason": "big"}}`, user, "shadow.max_tokens 0"},
		{`{"shadow": {"quick": "small", "reason": "big", "max_tokens": -1}}`, user, "shadow.max_tokens -1"},
		{`{"shadow": {"quick": "small", "reason": "big", "max_tokens": 1000, "tokens": 1}}`, user, "tokens"},
	} {
		if _, err := Parse([]byte(tc.json), tc.path, tc.path == project); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s in %s: %v, want %q", tc.json, tc.path, err, tc.want)
		}
	}
	if s, err := Resolve(nil, Flags{}, ""); err != nil || s.Shadow != nil {
		t.Errorf("by default %+v, %v", s.Shadow, err)
	}
	// A later file's holds whole, and its models are its provider's.
	first, later := parse(t, whole, false), parse(t, `{"shadow": {"quick": "s2", "reason": "b2", "max_tokens": 5}}`, false)
	if s, err := Resolve([]Layer{first, later}, Flags{}, ""); err != nil || s.Shadow == nil || *s.Shadow != (Shadow{Quick: "s2", Reason: "b2", MaxTokens: 5}) {
		t.Errorf("a later file's: %+v, %v", s.Shadow, err)
	}
	if s, err := Resolve([]Layer{first}, Flags{Provider: ptr("openrouter")}, ""); err != nil || s.Shadow == nil || s.Shadow.Quick != "" {
		t.Errorf("beside another provider: %+v, %v", s.Shadow, err)
	}
}

// Beside a catalogue the judges are entries of it, on any connection.
func TestShadowNamesEntries(t *testing.T) {
	with := func(quick, reason string) string {
		return catalogue[:len(catalogue)-1] + `, "shadow": {"quick": "` + quick + `", "reason": "` + reason + `", "max_tokens": 9}}`
	}
	s, err := Resolve([]Layer{parse(t, with("small", "claude"), false)}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	claude, _ := s.Entry("claude")
	if *s.Shadow != (Shadow{Quick: "org/small", Reason: claude.Model, MaxTokens: 9}) {
		t.Errorf("shadow = %+v", s.Shadow)
	}
	if _, err := Resolve([]Layer{parse(t, with("small", "org/big"), false)}, Flags{}, ""); err == nil || !strings.Contains(err.Error(), `shadow.reason "org/big": not an entry of models`) {
		t.Errorf("a raw id: %v", err)
	}
}
