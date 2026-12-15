package dax

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/config"
)

func TestPlaceEndRoundTrip(t *testing.T) {
	e := &placeEnd{}
	if got := e.get(); got != "" {
		t.Fatalf("a new place end is %q, want none", got)
	}
	for _, how := range []string{"return", "abandon", ""} {
		e.set(how)
		if got := e.get(); got != how {
			t.Errorf("after set %q, get is %q", how, got)
		}
	}
	ctx := withPlaceEnd(context.Background(), e)
	if got := placeEndFrom(ctx); got != e {
		t.Errorf("placeEndFrom(withPlaceEnd(e)) is %p, want %p", got, e)
	}
	if got := placeEndFrom(context.Background()); got != nil {
		t.Errorf("placeEndFrom with no place is %p, want nil", got)
	}
}

func TestReturnAndAbandon(t *testing.T) {
	for _, c := range []struct {
		line    string
		place   bool   // the session has a place
		running bool   // a run goes
		out     string // in the output
		err     string // in the error; empty for none
		quit    bool
		how     string // the place's end after the command
	}{
		{line: "/return", place: true, out: "the place is returned when the session ends", quit: true, how: "return"},
		{line: "/abandon", place: true, out: "the place is abandoned when the session ends", quit: true, how: "abandon"},
		{line: "/return", out: "this session has no box place", how: ""},
		{line: "/abandon", out: "this session has no box place", how: ""},
		{line: "/return", place: true, running: true, err: "/return waits for the run to end", how: ""},
		{line: "/abandon", place: true, running: true, err: "/abandon waits for the run to end", how: ""},
	} {
		ctx, pe := context.Background(), &placeEnd{}
		if c.place {
			ctx = withPlaceEnd(ctx, pe)
		}
		turn, ctl := &fakeTurn{}, &fakeControls{}
		r, err := command(ctx, turn, ctl, c.line, c.running)
		name := c.line
		if c.place {
			name += " (with a place)"
		}
		if c.running {
			name += " (running)"
		}
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: error %v, want one with %q", name, err, c.err)
		}
		if !strings.Contains(r.out, c.out) {
			t.Errorf("%s: output %q, want it to have %q", name, r.out, c.out)
		}
		if r.quit != c.quit {
			t.Errorf("%s: quit %v, want %v", name, r.quit, c.quit)
		}
		if got := pe.get(); got != c.how {
			t.Errorf("%s: place end %q, want %q", name, got, c.how)
		}
		if got := strings.Join(ctl.did, ";"); got != "" {
			t.Errorf("%s: controls asked %q, want nothing", name, got)
		}
	}
}

func TestBoxPath(t *testing.T) {
	// A host config whose profile names an MCP unit: the place maker does
	// not run it, so the box host keeps the session.
	mcp := box.HostConfig{
		Units: map[string]box.Unit{
			"workspace": {},
			"gh":        {Kind: box.KindMCP, Image: "node:24", Command: []string{"gh-mcp"}},
		},
		Profiles: map[string]box.Profile{"default": {Workspace: "workspace", MCP: []string{"gh"}}},
	}
	ssh := &config.SSHTarget{Host: "box.example"}
	checkout := &config.BoxCheckout{URL: "https://example.com/repo.git"}
	clone := config.BoxModeClone
	rw := config.BoxModeRW
	session := config.BoxLifetimeSession
	persistent := config.BoxLifetimePersistent
	for _, c := range []struct {
		name  string
		s     config.BoxSettings
		hc    box.HostConfig
		maker bool   // the place maker runs the session
		err   string // in the error; empty for none
	}{
		{name: "a local box with no units is a place", s: config.BoxSettings{Mode: clone, Lifetime: session}, maker: true},
		{name: "rw is a place's too", s: config.BoxSettings{Mode: rw, Lifetime: session}, maker: true},
		{name: "persistent is a place's too", s: config.BoxSettings{Mode: clone, Lifetime: persistent}, maker: true},
		{name: "a local box with MCP units stays on the box host", s: config.BoxSettings{Mode: clone, Lifetime: session}, hc: mcp},
		{name: "rw with MCP units is refused", s: config.BoxSettings{Mode: rw, Lifetime: session}, hc: mcp, err: `box.mode "rw" needs`},
		{name: "persistent with MCP units is refused", s: config.BoxSettings{Mode: clone, Lifetime: persistent}, hc: mcp, err: `box.lifetime "persistent" needs`},
		{name: "an ssh box host stays on the box host", s: config.BoxSettings{SSH: ssh, Mode: clone, Lifetime: session}},
		{name: "rw over ssh is refused", s: config.BoxSettings{SSH: ssh, Mode: rw, Lifetime: session}, err: `box.mode "rw" needs`},
		{name: "persistent over ssh is refused", s: config.BoxSettings{SSH: ssh, Mode: clone, Lifetime: persistent}, err: `box.lifetime "persistent" needs`},
		{name: "a checkout stays on the box host", s: config.BoxSettings{Checkout: checkout, Mode: clone, Lifetime: session}},
		{name: "rw with a checkout is refused", s: config.BoxSettings{Checkout: checkout, Mode: rw, Lifetime: session}, err: `box.mode "rw" needs`},
		{name: "a profile that is not there is an error", s: config.BoxSettings{Request: box.Request{Profile: "nope"}, Mode: clone, Lifetime: session}, hc: mcp, err: "box:"},
	} {
		got, err := boxPath(c.s, c.hc)
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: error %v, want one with %q", c.name, err, c.err)
		}
		if err == nil && got != c.maker {
			t.Errorf("%s: place maker %v, want %v", c.name, got, c.maker)
		}
	}
}
