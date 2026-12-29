package language

import (
	"encoding/json"
	"testing"
)

// A call made from a peer's directory names its file and its server's directory
// relative to it.
func TestACallMadeFromADirectory(t *testing.T) {
	for _, tc := range []struct{ tool, args, want string }{
		{"definition", `{"file":"a.go","line":3}`, `{"file":"sub/a.go","line":3}`},
		{"hover", `{"file":"/abs/a.go","line":3}`, `{"file":"/abs/a.go","line":3}`},
		{"references", `{"symbol":"T.M"}`, `{"file":"sub","symbol":"T.M"}`},
		{"symbols", `{"query":"x"}`, `{"file":"sub","query":"x"}`},
		{"diagnostics", `{"file":"pkg/b.go"}`, `{"file":"sub/pkg/b.go"}`},
		{"diagnostics", `{}`, `{}`},
		{"language_server", `{"action":"start","ecosystem":"go"}`, `{"action":"start","dir":"sub","ecosystem":"go"}`},
		{"language_server", `{"action":"stop","ecosystem":"go","dir":"pkg"}`, `{"action":"stop","dir":"sub/pkg","ecosystem":"go"}`},
		{"language_server", `{"action":"status"}`, `{"action":"status"}`},
		{"other", `{"file":"a"}`, `{"file":"a"}`},
	} {
		if got := string(inDir("sub", tc.tool, json.RawMessage(tc.args))); got != tc.want {
			t.Errorf("%s %s: %s, want %s", tc.tool, tc.args, got, tc.want)
		}
	}
	if got := string(inDir("", "definition", json.RawMessage(`{"file":"a.go"}`))); got != `{"file":"a.go"}` {
		t.Errorf("no directory: %s", got)
	}
}
