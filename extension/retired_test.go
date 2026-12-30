package extension

import (
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
)

// What an extension gives for a name it declares retired, to draw the
// records that hold its calls, gives way to an extension that has a tool
// of the name, in either order; of two that retired it the first is kept,
// and two that have it are still an error.
func TestARetiredNamesDrawingGivesWay(t *testing.T) {
	gone := Extension{
		Name: "old", Retired: map[string]string{"fork": ""},
		Renderers: func(string) toolview.Renderers { return toolview.Renderers{"fork": nil} },
		Origins:   map[string]toolview.Origin{"fork": toolview.Harness},
	}
	has := func(name string) Extension {
		return Extension{
			Name:      name,
			Renderers: func(string) toolview.Renderers { return toolview.Renderers{"fork": nil} },
			Origins:   map[string]toolview.Origin{"fork": toolview.Unknown},
		}
	}
	alsoGone := gone
	alsoGone.Name = "older"
	alsoGone.Origins = map[string]toolview.Origin{"fork": toolview.Workspace}
	for _, tc := range []struct {
		name    string
		exts    []Extension
		want    toolview.Origin
		refused bool
	}{
		{name: "alone", exts: []Extension{gone}, want: toolview.Harness},
		{name: "before the one that has it", exts: []Extension{gone, has("new")}, want: toolview.Unknown},
		{name: "after the one that has it", exts: []Extension{has("new"), gone}, want: toolview.Unknown},
		{name: "two that retired it: the first", exts: []Extension{gone, alsoGone}, want: toolview.Harness},
		{name: "two that have it", exts: []Extension{gone, has("new"), has("other")}, refused: true},
	} {
		origins, err := Origins(tc.exts)
		if _, rerr := Renderers("", tc.exts); (rerr != nil) != tc.refused || (err != nil) != tc.refused {
			t.Errorf("%s: renderers %v, origins %v, want refused %v", tc.name, rerr, err, tc.refused)
			continue
		}
		if !tc.refused && origins("fork") != tc.want {
			t.Errorf("%s: origin %v, want %v", tc.name, origins("fork"), tc.want)
		}
	}
}
