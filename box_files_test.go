package dax

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A session with box.files is run only in a box host whose workspace unit's
// project has that mode; an empty files asks for none, and the MCP units do
// not count.
func TestABoxHostsWorkspaceUnitMustHaveTheFilesModeTheSessionAsks(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
		raw  string
		err  string // a part of the error, when there is one
	}{
		{"no files asked for is no check", "", "", ""},
		{"no files asked for, whatever the box host says", "", `{"units":[{"kind":"workspace","files":"project rw"}]}`, ""},
		{"clone matches a workspace unit's clone", "clone", `{"profile":"go","units":[{"name":"go","kind":"workspace","files":"project clone"}]}`, ""},
		{"rw matches a workspace unit's rw", "rw", `{"profile":"go","units":[{"name":"go","kind":"workspace","files":"project rw"}]}`, ""},
		{"the state beside the project is not the project's mode", "clone", `{"profile":"go","units":[{"name":"go","kind":"workspace","files":"project clone, state rw"}]}`, ""},
		{"an MCP unit's project is not the workspace's", "clone", `{"profile":"go","units":[{"name":"gh","kind":"mcp","files":"project rw"},{"name":"go","kind":"workspace","files":"project clone"}]}`, ""},
		{"clone asked, rw given", "clone", `{"profile":"go","units":[{"name":"go","kind":"workspace","files":"project rw"}]}`, `has files "project rw"; this session's box.files asks for "clone"`},
		{"rw asked, clone given", "rw", `{"profile":"go","units":[{"name":"go","kind":"workspace","files":"project clone"}]}`, `has files "project clone"; this session's box.files asks for "rw"`},
		{"rw asked, the project none", "rw", `{"profile":"go","units":[{"name":"go","kind":"workspace","files":"none"}]}`, `has files "none"`},
		{"clone asked, the project only in an MCP unit", "clone", `{"profile":"go","units":[{"name":"gh","kind":"mcp","files":"project clone"}]}`, "names no workspace unit"},
		{"no workspace unit", "rw", `{"profile":"go","units":[{"name":"gh","kind":"mcp","files":"project rw"}]}`, "names no workspace unit"},
		{"no units", "clone", `{"profile":"go"}`, "names no workspace unit"},
		{"an answer that is not JSON", "clone", `{"units":`, "the box host's answer"},
		{"no answer at all", "clone", "", "the box host's answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkBoxFiles(tc.want, json.RawMessage(tc.raw))
			if tc.err == "" {
				if err != nil {
					t.Fatalf("checkBoxFiles(%q) = %v, want nil", tc.want, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("checkBoxFiles(%q) = %v, want an error with %q", tc.want, err, tc.err)
			}
		})
	}
}

// The box host's notes are read from its answer; an answer with none, or
// one that is not JSON, gives none.
func TestBoxNotesAreReadFromTheAnswer(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{"notes", `{"profile":"default","units":[],"notes":["/src/a: starts from dax/aaaaaaaa/main","node_modules/big: left out"]}`, []string{"/src/a: starts from dax/aaaaaaaa/main", "node_modules/big: left out"}},
		{"none", `{"profile":"default","units":[]}`, nil},
		{"not JSON", `{`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := boxNotes(json.RawMessage(tc.raw)); !slices.Equal(got, tc.want) {
				t.Errorf("boxNotes = %q, want %q", got, tc.want)
			}
		})
	}
}
