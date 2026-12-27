package dax

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/policy"
)

// runningControls are a session's controls whose run's state is set: all
// the place-end command reads of them.
type runningControls struct {
	agent.Controls
	running bool
}

func (c runningControls) State() agentturn.State { return agentturn.State{Running: c.running} }

// The served place-end command ends the serving with the choice the
// person made, and refuses what the local /return and /abandon refuse.
func TestServedPlaceEndCommand(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		raw     string
		place   bool
		running bool
		// wantErr is a part of the refusal; empty when the command runs.
		wantErr string
		// wantHow is the place's choice once the command ran.
		wantHow string
	}{
		{name: "return", raw: `{"how":"return"}`, place: true, wantHow: "return"},
		{name: "abandon", raw: `{"how":"abandon"}`, place: true, wantHow: "abandon"},
		{name: "no box place", raw: `{"how":"return"}`, wantErr: "this session has no box place: its tools run on this machine"},
		{name: "a run in flight", raw: `{"how":"return"}`, place: true, running: true, wantErr: "/return waits for the run to end"},
		{name: "an unknown choice", raw: `{"how":"keep"}`, place: true, wantErr: `how "keep": want return or abandon`},
		{name: "no choice", raw: `{}`, place: true, wantErr: `how "": want return or abandon`},
		{name: "no arguments", raw: ``, place: true, wantErr: "arguments required"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var pe *placeEnd
			if c.place {
				pe = &placeEnd{}
			}
			stopped := 0
			end := sessionEnd{place: pe, stop: func() { stopped++ }}
			ctl := runningControls{running: c.running}
			cmd, ok := serveCommands(ctl, nil, "", end)[cmdPlaceEnd]
			if !ok {
				t.Fatal("no place-end command served")
			}
			_, err := cmd.Run(t.Context(), json.RawMessage(c.raw))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Errorf("place-end = %v, want a refusal with %q", err, c.wantErr)
				}
				if stopped != 0 {
					t.Errorf("a refused place-end stopped the serving %d times", stopped)
				}
				if pe != nil && pe.get() != "" {
					t.Errorf("a refused place-end set the place to %q", pe.get())
				}
				return
			}
			if err != nil {
				t.Fatalf("place-end: %v", err)
			}
			if got := pe.get(); got != c.wantHow {
				t.Errorf("the place's choice is %q, want %q", got, c.wantHow)
			}
			if stopped != 1 {
				t.Errorf("place-end stopped the serving %d times, want once", stopped)
			}
		})
	}
}

// The first choice holds: a second place-end (return, then abandon) is
// refused naming the first, and the serving stops once, for the first.
func TestServedPlaceEndFirstChoiceHolds(t *testing.T) {
	t.Parallel()
	pe := &placeEnd{}
	stopped := 0
	end := sessionEnd{place: pe, stop: func() { stopped++ }}
	cmd, ok := serveCommands(runningControls{}, nil, "", end)[cmdPlaceEnd]
	if !ok {
		t.Fatal("no place-end command served")
	}
	if _, err := cmd.Run(t.Context(), json.RawMessage(`{"how":"return"}`)); err != nil {
		t.Fatalf("place-end return: %v", err)
	}
	_, err := cmd.Run(t.Context(), json.RawMessage(`{"how":"abandon"}`))
	if err == nil || !strings.Contains(err.Error(), "the session is already ending: /return was asked") {
		t.Errorf("a second place-end = %v, want a refusal naming /return", err)
	}
	if got := pe.get(); got != "return" {
		t.Errorf("the place's choice is %q after the refusal, want return", got)
	}
	if stopped != 1 {
		t.Errorf("place-end stopped the serving %d times, want once", stopped)
	}
}

// The attached view says the request was made and that the serving process
// says how it went, naming the choice.
func TestAnAttachedEndSaysHowItWent(t *testing.T) {
	t.Parallel()
	for how, want := range map[string]string{
		"return":  "asked the served session to end and return its place; the serving process says how it went",
		"abandon": "asked the served session to end and abandon its place; the serving process says how it went",
	} {
		if got := servedEndSaid(how); got != want {
			t.Errorf("servedEndSaid(%s) = %q, want %q", how, got, want)
		}
	}
}

// An attached view's /return and /abandon end the served session with the
// choice, as the person's own do in the serving process: the place's end
// is set and dax serve stops.
func TestAnAttachedViewEndsAServedPlaceWithItsChoice(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"return", "abandon"} {
		t.Run(how, func(t *testing.T) {
			pe := &placeEnd{}
			s := startServeIn(t, &steps{}, policy.Rules{}, nil, nil, pe)
			r := s.attach()
			r.type_("/" + how + "\r")
			select {
			case err := <-s.done:
				if err != nil {
					t.Fatalf("dax serve ended with %v", err)
				}
				// The cleanup waits on done too.
				s.done <- nil
			case <-time.After(patience):
				t.Fatalf("the served session did not end after /%s", how)
			}
			if got := pe.get(); got != how {
				t.Errorf("the served place's choice is %q, want %q", got, how)
			}
		})
	}
}
