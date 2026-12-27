package toolrender

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"
)

// The list the model reads is drawn for a person: what each task is about first,
// unquoted, its id last. One of an older form is left to the client.
func TestTheTaskListIsDrawn(t *testing.T) {
	r := Tasks()["tasks"]
	for _, tc := range []struct {
		name, out string
		head      string
		body      []string
		declined  bool
	}{
		{name: "none", out: "no tasks", head: "no tasks"},
		{name: "many", out: "3 running\n" +
			`  4WZNP0AD  1h05m  "dax-worker: A small view"  "it waits for an approval"` + "\n" +
			`  9QK2M7TX   22m  "links-worker: First \"land\" it"  "said 40s ago: \"make check is green\""` + "\n" +
			`  83de1f02    1m  mcp__ci__deploy "{\"env\":\"prod\"}"  (started by the agent bee)` + "\n" +
			"ended or out of reach, with no result coming to you, the latest first\n" +
			`  "a b\nc"  "make lint"  failed  "it panicked"` + "\n" +
			"45 of yours ended. The result of each is delivered once, by itself.",
			head: "3 running",
			body: []string{
				"dax-worker: A small view · 1h05m · it waits for an approval · 4WZNP0AD",
				`links-worker: First "land" it · 22m · said 40s ago: "make check is green" · 9QK2M7TX`,
				`mcp__ci__deploy {"env":"prod"} · 1m · (started by the agent bee) · 83de1f02`,
				"ended or out of reach, with no result coming to you, the latest first",
				"make lint · failed  it panicked · a b c",
				"45 of yours ended. The result of each is delivered once, by itself.",
			}},
		{name: "an older one", out: "[abc] background (call c1) working for 3s", declined: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := view.Call{Name: "tasks", Args: `{}`, Output: tc.out, State: view.CallEnded}
			head, ok := r.Head(c)
			body, bodied := r.Body(c, true)
			if ok == tc.declined || bodied == tc.declined {
				t.Fatalf("head %v %v, body %v", head.String(), ok, bodied)
			}
			var got []string
			for _, l := range body {
				got = append(got, l.String())
			}
			if head.String() != tc.head || !slices.Equal(got, tc.body) {
				t.Errorf("drawn %q\n%q\nwant %q\n%q", head.String(), got, tc.head, tc.body)
			}
		})
	}
}
