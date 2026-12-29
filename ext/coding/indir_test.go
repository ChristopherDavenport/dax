package coding

import (
	"encoding/json"
	"testing"
)

// A call made from a peer's directory has its relative paths joined to it and its
// command started there; an absolute path and a call of any other tool are left.
func TestACallMadeFromADirectory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool, args, want string
	}{
		{"read", `{"path":"a.go","offset":2}`, `{"offset":2,"path":"sub/a.go"}`},
		{"write", `{"path":"../x.txt","content":"c"}`, `{"content":"c","path":"x.txt"}`},
		{"edit", `{"path":"/abs/a.go","old_string":"a","new_string":"b"}`, `{"new_string":"b","old_string":"a","path":"/abs/a.go"}`},
		{"ls", `{}`, `{"path":"sub"}`},
		{"glob", `{"pattern":"*.go"}`, `{"path":"sub","pattern":"*.go"}`},
		{"grep", `{"pattern":"x","path":"pkg"}`, `{"path":"sub/pkg","pattern":"x"}`},
		{"grep", `{"pattern":"x","paths":["a","/abs"]}`, `{"paths":["sub/a","/abs"],"pattern":"x"}`},
		{"bash", `{"command":"go test ./..."}`, `{"command":"cd sub \u0026\u0026 go test ./..."}`},
		{"background", `{"action":"start","command":"make"}`, `{"action":"start","command":"cd sub \u0026\u0026 make"}`},
		{"background", `{"action":"list"}`, `{"action":"list"}`},
		{"other", `{"path":"a"}`, `{"path":"a"}`},
		{"read", `not json`, `not json`},
		{"read", `{"path":3}`, `{"path":3}`},
	} {
		if got := string(inDir("sub", tc.tool, json.RawMessage(tc.args))); got != tc.want {
			t.Errorf("%s %s: %s, want %s", tc.tool, tc.args, got, tc.want)
		}
	}
	if got := string(inDir("", "read", json.RawMessage(`{"path":"a"}`))); got != `{"path":"a"}` {
		t.Errorf("no directory: %s", got)
	}
	if got := string(inDir("my dir", "bash", json.RawMessage(`{"command":"ls"}`))); got != `{"command":"cd 'my dir' \u0026\u0026 ls"}` {
		t.Errorf("a directory with a space: %s", got)
	}
}
