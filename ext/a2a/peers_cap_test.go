package a2a

// The cap on a configured peer's reports (capReports) and the consent a
// created peer's agent decides its calls' events by (peerConsent).

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
)

func TestAPeersConsentIsForThePeerToolsAlone(t *testing.T) {
	if peerConsent(nil) != nil {
		t.Error("a session with no consent gives its peers one")
	}
	var asked []string
	consent := peerConsent(func(_ context.Context, call agentturn.ConsentCall) string {
		asked = append(asked, call.Tool)
		return "yes"
	})
	if got := consent(t.Context(), agentturn.ConsentCall{CallID: "1", Tool: "bash"}); got != "" {
		t.Errorf("bash has the consent %q, want none", got)
	}
	if got := consent(t.Context(), agentturn.ConsentCall{CallID: "2", Tool: SendTool}); got != "yes" {
		t.Errorf("%s has the consent %q, want yes", SendTool, got)
	}
	// The inner func forgets what it kept of a call only when asked.
	if want := []string{"bash", SendTool}; !slices.Equal(asked, want) {
		t.Errorf("asked about %q, want %q", asked, want)
	}
}

// keptSink keeps the names of the events and the cursors of the gaps it
// takes.
type keptSink struct{ events, gaps []string }

func (s *keptSink) Emit(_ context.Context, ev agenttool.EventOccurrence) error {
	s.events = append(s.events, ev.Name)
	return nil
}

func (s *keptSink) Gap(_ context.Context, cursor string) error {
	s.gaps = append(s.gaps, cursor)
	return nil
}

// positionedSink is a keptSink that takes positions.
type positionedSink struct {
	keptSink
	positions []string
}

func (s *positionedSink) Position(_ context.Context, cursor string) error {
	s.positions = append(s.positions, cursor)
	return nil
}

func TestACallTakesSoManyReports(t *testing.T) {
	ctx := t.Context()
	if _, ok := agenttool.EventsFrom(capReports(ctx)); ok {
		t.Error("a call with no inbox is given one")
	}
	sink := &keptSink{}
	got, ok := agenttool.EventsFrom(capReports(agenttool.ContextWithEvents(ctx, sink)))
	if !ok {
		t.Fatal("no inbox")
	}
	// Reports and messages are counted together.
	report := agenttool.EventOccurrence{ID: "r", Name: a2atool.ArtifactEvent}
	message := agenttool.EventOccurrence{ID: "m", Name: a2atool.MessageEvent}
	for i := range maxReports {
		if err := got.Emit(ctx, []agenttool.EventOccurrence{report, message}[i%2]); err != nil {
			t.Fatalf("event %d: %v", i+1, err)
		}
	}
	for _, ev := range []agenttool.EventOccurrence{report, message} {
		if err := got.Emit(ctx, ev); err == nil {
			t.Errorf("a %s past %d was taken", ev.Name, maxReports)
		}
	}
	if err := got.Emit(ctx, agenttool.EventOccurrence{ID: "o", Name: "other"}); err != nil {
		t.Errorf("another event: %v", err)
	}
	if err := got.Gap(ctx, "c1"); err != nil {
		t.Errorf("a gap: %v", err)
	}
	if n := len(sink.events); n != maxReports+1 || sink.events[n-1] != "other" {
		t.Errorf("the inbox took %d events, want %d reports and the other one", n, maxReports)
	}
	if !slices.Equal(sink.gaps, []string{"c1"}) {
		t.Errorf("the inbox took the gaps %q", sink.gaps)
	}
	if _, ok := got.(agenttool.EventPositioner); ok {
		t.Error("the capped inbox takes positions, which the inbox does not")
	}

	positioned := &positionedSink{}
	p, ok := capSink(positioned).(agenttool.EventPositioner)
	if !ok {
		t.Fatal("the capped inbox takes no positions, which the inbox does")
	}
	if err := p.Position(ctx, "c2"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(positioned.positions, []string{"c2"}) {
		t.Errorf("the inbox took the positions %q", positioned.positions)
	}
}

// The cap is a configured peer's tool's, counted anew for each call.
func TestOnlyAConfiguredPeersCallsHaveTheirReportsCapped(t *testing.T) {
	const reports = maxReports + 8
	emitting := agenttool.NewFunc(SendTool, "emits reports", json.RawMessage(`{"type":"object"}`),
		func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
			sink, ok := agenttool.EventsFrom(ctx)
			if !ok {
				return agenttool.Result{}, nil
			}
			for range reports {
				_ = sink.Emit(ctx, agenttool.EventOccurrence{ID: "r", Name: a2atool.ArtifactEvent})
			}
			return agenttool.Result{}, nil
		})
	for _, c := range []struct {
		name   string
		capped bool
		want   int
	}{
		{"configured", true, 2 * maxReports},
		{"created", false, 2 * reports},
	} {
		t.Run(c.name, func(t *testing.T) {
			sink := &keptSink{}
			ctx := agenttool.ContextWithEvents(t.Context(), sink)
			tool := exchanged{Tool: emitting, capsReports: c.capped}
			for range 2 {
				if _, err := tool.Execute(ctx, agenttool.Call{ID: "1", Args: json.RawMessage(`{}`)}); err != nil {
					t.Fatal(err)
				}
			}
			if n := len(sink.events); n != c.want {
				t.Errorf("two calls emitted %d reports, want %d", n, c.want)
			}
		})
	}
}
