package dax

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// fakeBox answers the box's lifecycle tools: each tool gives res's answer,
// or err for every call, and the tools called are recorded in order.
type fakeBox struct {
	res   map[string]agenttool.Result
	err   error
	tools []string
}

func (f *fakeBox) Call(_ context.Context, c connect.Call) (agenttool.Result, error) {
	f.tools = append(f.tools, c.Tool)
	return f.res[c.Tool], f.err
}

// answerJSON is the text result of v as JSON, the way the box answers.
func answerJSON(t *testing.T, v any) agenttool.Result {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return agenttool.Text(string(b))
}

func TestEndPlace(t *testing.T) {
	returned := answerJSON(t, agentworkspace.Returned{Notes: []string{"the work landed"}})
	for _, c := range []struct {
		name       string
		how        string // /return or /abandon, or "" for none
		persistent bool
		err        error
		tool       string // the lifecycle tool called, "" for none
		announce   string // said before the call, "" for none
		out        string // in the output
	}{
		{name: "a session's place is returned", tool: "return", announce: "returning place p1 (gives up after 10m0s; Ctrl-C leaves it for the next session's sweep)", out: "place p1 returned:\n  the work landed"},
		{name: "/abandon abandons it", how: "abandon", tool: "abandon", announce: "abandoning place p1 (gives up after 10m0s; Ctrl-C leaves it for the next session's sweep)", out: "place p1 abandoned:\n  the work landed"},
		{name: "a persistent place no command ended is left running", persistent: true, out: "place p1 left running (persistent)"},
		{name: "a persistent place /return ended is returned", how: "return", persistent: true, tool: "return", announce: "returning place p1 (gives up after 10m0s;", out: "place p1 returned:"},
		{name: "a failed return is said", tool: "return", announce: "returning place p1 (gives up after 10m0s;", err: errors.New("the box is gone"), out: "place p1: the box is gone"},
		{name: "a failed abandon is said", how: "abandon", tool: "abandon", announce: "abandoning place p1 (gives up after 10m0s;", err: errors.New("the box is gone"), out: "place p1: the box is gone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeBox{res: map[string]agenttool.Result{"return": returned, "abandon": returned}, err: c.err}
			e := &placeEnd{}
			e.set(c.how)
			var out bytes.Buffer
			endPlace(context.Background(), boxplace.NewLifecycle(f), "p1", e, c.persistent, &out)
			want := []string{}
			if c.tool != "" {
				want = []string{c.tool}
			}
			if !slices.Equal(f.tools, want) {
				t.Errorf("lifecycle tools called %v, want %v", f.tools, want)
			}
			if !strings.Contains(out.String(), c.out) {
				t.Errorf("output %q, want it to have %q", out.String(), c.out)
			}
			if c.announce == "" {
				if got := out.String(); strings.Contains(got, "gives up after") {
					t.Errorf("output %q, want no announce line", got)
				}
				return
			}
			// The announce line comes before the result: the wait it names is
			// the call's, and the result is the call's end.
			at := strings.Index(out.String(), c.announce)
			if at < 0 {
				t.Fatalf("output %q, want it to have the announce line %q", out.String(), c.announce)
			}
			if res := strings.Index(out.String(), c.out); res < at+len(c.announce) {
				t.Errorf("output %q: the result %q comes before the announce line %q", out.String(), c.out, c.announce)
			}
		})
	}
}

// placeP2 is the place a make answers with, persistent or not, with no network
// beyond none.
func placeP2(persistent bool) agentworkspace.Made {
	return agentworkspace.Made{ID: "p2", Persistent: persistent, Place: agentworkspace.Place{Network: &agentworkspace.Network{Mode: agentworkspace.NetworkNone}}}
}

// startPlace sweeps first, says what the sweep did, then makes the place and
// says what the make did: a made place with its network (and, persistent, that
// it outlives the session), or a found running persistent place. A box that
// sends no found reads as made.
func TestStartPlace(t *testing.T) {
	const foundLine = "place p2 found running (persistent); it keeps the image, mode and network it was made with; /return or /abandon it to take a changed config"
	const madeLine = "place p2 made (clone, network none)"
	const persistentLine = "persistent: the place outlives this session; /return or /abandon ends it"
	swept := answerJSON(t, []agentworkspace.Swept{{ID: "old", Action: "returned"}})
	for _, c := range []struct {
		name     string
		lifetime string
		answer   map[string]any // the make's answer
		want     []string       // in the output
		notWant  []string       // not in the output
	}{
		{
			name:     "a session place is made, with no persistent line",
			lifetime: config.BoxLifetimeSession,
			answer:   map[string]any{"made": placeP2(false)},
			want:     []string{madeLine},
			notWant:  []string{foundLine, persistentLine},
		},
		{
			name:     "a persistent place the box does not say it found is made",
			lifetime: config.BoxLifetimePersistent,
			answer:   map[string]any{"made": placeP2(true)},
			want:     []string{madeLine, persistentLine},
			notWant:  []string{foundLine},
		},
		{
			name:     "found false is made",
			lifetime: config.BoxLifetimePersistent,
			answer:   map[string]any{"made": placeP2(true), "found": false},
			want:     []string{madeLine, persistentLine},
			notWant:  []string{foundLine},
		},
		{
			name:     "found true says the place was found running, not made",
			lifetime: config.BoxLifetimePersistent,
			answer:   map[string]any{"made": placeP2(true), "found": true},
			want:     []string{foundLine},
			notWant:  []string{madeLine, persistentLine},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeBox{res: map[string]agenttool.Result{"sweep": swept, "make": answerJSON(t, c.answer)}}
			var out bytes.Buffer
			placed, err := startPlace(context.Background(), boxplace.NewLifecycle(f), config.BoxSettings{Mode: config.BoxModeClone, Lifetime: c.lifetime}, &out)
			if err != nil {
				t.Fatal(err)
			}
			if placed.ID != "p2" {
				t.Errorf("made place %q, want p2", placed.ID)
			}
			if want := []string{"sweep", "make"}; !slices.Equal(f.tools, want) {
				t.Errorf("lifecycle tools called %v, want %v", f.tools, want)
			}
			if want := "place old: returned"; !strings.Contains(out.String(), want) {
				t.Errorf("output %q, want it to have %q", out.String(), want)
			}
			for _, want := range c.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output %q, want it to have %q", out.String(), want)
				}
			}
			for _, notWant := range c.notWant {
				if strings.Contains(out.String(), notWant) {
					t.Errorf("output %q, want it not to have %q", out.String(), notWant)
				}
			}
		})
	}
}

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
	// Host configs whose profile names an MCP unit: one that mounts nothing
	// runs beside a place, and one that mounts files keeps the box host.
	unit := func(files *box.Files) box.HostConfig {
		return box.HostConfig{
			Units: map[string]box.Unit{
				"workspace": {},
				"gh":        {Kind: box.KindMCP, Image: "node:24", Command: []string{"gh-mcp"}, Files: files},
			},
			Profiles: map[string]box.Profile{"default": {Workspace: "workspace", MCP: []string{"gh"}}},
		}
	}
	mcp, mounts, state := unit(nil), unit(&box.Files{Project: box.FilesRO}), unit(&box.Files{State: box.FilesRW})
	ssh := &config.SSHTarget{Host: "box.example"}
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
		note  bool   // the session says why it is on the box host
	}{
		{name: "a local box with no units is a place", s: config.BoxSettings{Mode: clone, Lifetime: session}, maker: true},
		{name: "rw is a place's too", s: config.BoxSettings{Mode: rw, Lifetime: session}, maker: true},
		{name: "persistent is a place's too", s: config.BoxSettings{Mode: clone, Lifetime: persistent}, maker: true},
		{name: "MCP units that mount nothing run beside a place", s: config.BoxSettings{Mode: clone, Lifetime: session}, hc: mcp, maker: true},
		{name: "rw with such units is a place's", s: config.BoxSettings{Mode: rw, Lifetime: persistent}, hc: mcp, maker: true},
		{name: "a unit with the project stays on the box host", s: config.BoxSettings{Mode: clone, Lifetime: session}, hc: mounts, note: true},
		{name: "a unit with a state directory does too", s: config.BoxSettings{Mode: clone, Lifetime: session}, hc: state, note: true},
		{name: "rw with a unit that mounts files is refused", s: config.BoxSettings{Mode: rw, Lifetime: session}, hc: mounts, err: `box.mode "rw" needs`, note: true},
		{name: "persistent with a unit that mounts files is refused", s: config.BoxSettings{Mode: clone, Lifetime: persistent}, hc: mounts, err: `box.lifetime "persistent" needs`, note: true},
		{name: "an ssh box host stays on the box host", s: config.BoxSettings{SSH: ssh, Mode: clone, Lifetime: session}},
		{name: "rw over ssh is refused", s: config.BoxSettings{SSH: ssh, Mode: rw, Lifetime: session}, err: `box.mode "rw" needs`},
		{name: "persistent over ssh is refused", s: config.BoxSettings{SSH: ssh, Mode: clone, Lifetime: persistent}, err: `box.lifetime "persistent" needs`},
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
		const note = "box: the MCP units gh mount files, so this box runs on the box host"
		if got := boxHostNote(c.s, c.hc); strings.HasPrefix(got, note) != c.note || !c.note && got != "" {
			t.Errorf("%s: note %q", c.name, got)
		}
	}
}
