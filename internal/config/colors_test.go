package config

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/console"
)

// The colors block is read as the console's palette: names, numbers and
// #rrggbb as status.colors takes them, "none" for no band behind the
// person's messages, each key from the last user layer that sets it.
func TestTheColorsBlockIsReadMergedAndMapped(t *testing.T) {
	first, err := Parse([]byte(`{"colors":{"user":"blue","agent":"#2aa198","workspace":"3","user_background":"NONE"}}`), "/u/config.json", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Parse([]byte(`{"colors":{"agent":"green","harness":"208","unknown":"magenta","running":"#d33682"}}`), "/u/more.json", false)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Resolve([]Layer{first, second}, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := console.Palette{User: "4", Agent: "2", Workspace: "3", Harness: "208", Unknown: "5", Running: "#d33682", UserBackground: "none"}
	if got := s.Colors.Palette(); got != want {
		t.Errorf("palette %+v, want %+v", got, want)
	}
	// No block keeps the console's defaults: the zero Palette.
	s, err = Resolve(nil, Flags{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Colors != nil || s.Colors.Palette() != (console.Palette{}) {
		t.Errorf("no colors block resolved to %+v", s.Colors)
	}
}

func TestABadColorsBlockFailsWithThePath(t *testing.T) {
	for _, tc := range []struct{ name, json, want string }{
		{"unknown key", `{"colors":{"tools":"red"}}`, `unknown field "tools"`},
		{"unknown color", `{"colors":{"harness":"chartreuse"}}`, `colors.harness: "chartreuse" is not a color`},
		{"none is for the band", `{"colors":{"user":"none"}}`, `colors.user: "none" is not a color`},
		{"out of range", `{"colors":{"running":"256"}}`, `colors.running: "256" is not a color`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.json), "/u/config.json", false)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "/u/config.json") {
				t.Fatalf("err %v, want %q with the path", err, tc.want)
			}
		})
	}
	// The colors are the user's: a repository does not set them.
	if _, err := Parse([]byte(`{"colors":{"user":"red"}}`), "/p/.dax/config.json", true); err == nil || !strings.Contains(err.Error(), "colors: a project file may only tighten") {
		t.Fatalf("a project's colors block: %v", err)
	}
}
