package config

import (
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/console"
)

// Colors are the colors the terminal client draws the conversation in,
// as the user's file gives them: each a color name, an ANSI number from
// 0 to 255 or #rrggbb, as status.colors takes one. An empty key keeps
// the client's default (console.Palette's, Solarized's accents).
type Colors struct {
	// User is the person's dot and label; Agent the agent's.
	User  string `json:"user,omitempty"`
	Agent string `json:"agent,omitempty"`
	// Workspace, Harness and Unknown are the calls of a tool that acts
	// in the workspace, of the agent's own machinery, and of a tool no
	// extension classifies (extension.Extension.Origins).
	Workspace string `json:"workspace,omitempty"`
	Harness   string `json:"harness,omitempty"`
	Unknown   string `json:"unknown,omitempty"`
	// Running is the run line while a run goes.
	Running string `json:"running,omitempty"`
	// UserBackground is the band behind the person's own messages;
	// "none" draws no band.
	UserBackground string `json:"user_background,omitempty"`
}

// fields are c's keys and their values, for validation and merging.
func (c *Colors) fields() []struct {
	name string
	v    *string
} {
	return []struct {
		name string
		v    *string
	}{
		{"user", &c.User}, {"agent", &c.Agent}, {"workspace", &c.Workspace}, {"harness", &c.Harness},
		{"unknown", &c.Unknown}, {"running", &c.Running}, {"user_background", &c.UserBackground},
	}
}

// check validates the block and puts its colors in the console's terms.
func (c *Colors) check() error {
	for _, f := range c.fields() {
		if *f.v == "" {
			continue
		}
		if f.name == "user_background" && strings.EqualFold(*f.v, "none") {
			*f.v = "none"
			continue
		}
		v, ok := statusColor(*f.v)
		if !ok {
			want := ""
			if f.name == "user_background" {
				want = ", or none for no band"
			}
			return fmt.Errorf("colors.%s: %q is not a color; want a name (%s), a number from 0 to 255 or #rrggbb%s", f.name, *f.v, strings.Join(sortedKeys(statusColorNames), ", "), want)
		}
		*f.v = v
	}
	return nil
}

// merge lays over's set keys over c's.
func (c *Colors) merge(over *Colors) {
	of := over.fields()
	for i, f := range c.fields() {
		if v := *of[i].v; v != "" {
			*f.v = v
		}
	}
}

// Palette is the block as the console takes it; nil is the defaults.
func (c *Colors) Palette() console.Palette {
	if c == nil {
		return console.Palette{}
	}
	return console.Palette{User: c.User, Agent: c.Agent, Workspace: c.Workspace, Harness: c.Harness, Unknown: c.Unknown, Running: c.Running, UserBackground: c.UserBackground}
}
