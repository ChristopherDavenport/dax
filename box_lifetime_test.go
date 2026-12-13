package dax

import (
	"encoding/json"
	"strings"
	"testing"
)

// A session with box.lifetime is run only in a box host whose workspace
// unit has that lifetime; an empty lifetime is kept, and the MCP units
// do not count.
func TestABoxHostsWorkspaceUnitMustHaveTheLifetimeTheSessionAsks(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
		raw  string
		err  string // a part of the error, when there is one
	}{
		{"no lifetime asked for is no check", "", "", ""},
		{"no lifetime asked for, whatever the box host says", "", `{"units":[{"kind":"workspace","lifetime":"process"}]}`, ""},
		{"process matches a process workspace unit", "process", `{"profile":"go","units":[{"name":"go","kind":"workspace","lifetime":"process"}]}`, ""},
		{"kept matches a workspace unit with no lifetime", "kept", `{"profile":"go","units":[{"name":"go","kind":"workspace"}]}`, ""},
		{"kept matches a workspace unit that says kept", "kept", `{"profile":"go","units":[{"name":"go","kind":"workspace","lifetime":"kept"}]}`, ""},
		{"an MCP unit's lifetime is not the workspace's", "kept", `{"profile":"go","units":[{"name":"gh","kind":"mcp","lifetime":"process"},{"name":"go","kind":"workspace"}]}`, ""},
		{"process asked, kept given", "process", `{"profile":"go","units":[{"name":"go","kind":"workspace"}]}`, `has lifetime "kept"; this session's box.lifetime asks for "process"`},
		{"kept asked, process given", "kept", `{"profile":"go","units":[{"name":"go","kind":"workspace","lifetime":"process"}]}`, `has lifetime "process"; this session's box.lifetime asks for "kept"`},
		{"no workspace unit", "process", `{"profile":"go","units":[{"name":"gh","kind":"mcp","lifetime":"process"}]}`, "names no workspace unit"},
		{"no units", "process", `{"profile":"go"}`, "names no workspace unit"},
		{"an answer that is not JSON", "process", `{"units":`, "the box host's answer"},
		{"no answer at all", "process", "", "the box host's answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkBoxLifetime(tc.want, json.RawMessage(tc.raw))
			if tc.err == "" {
				if err != nil {
					t.Fatalf("checkBoxLifetime(%q) = %v, want nil", tc.want, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("checkBoxLifetime(%q) = %v, want an error with %q", tc.want, err, tc.err)
			}
		})
	}
}
