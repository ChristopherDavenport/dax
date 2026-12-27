package agent

import (
	"context"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// watcher is an extension whose tool "watch" runs as a task that, once
// emit is closed, emits the event ev-1, and ends once end is closed;
// rules are the extension's own.
func watcher(emit, end <-chan struct{}, rules policy.Rules) extension.Extension {
	tool := agenttool.New("watch", "watch something in the background", func(ctx context.Context, _ struct{}) (agenttool.Result, error) {
		return agenttool.RunAsTask(ctx, agenttool.Text("watching"), func(ctx context.Context) (agenttool.Result, error) {
			select {
			case <-emit:
			case <-ctx.Done():
				return agenttool.Result{}, ctx.Err()
			}
			if sink, ok := agenttool.EventsFrom(ctx); ok {
				_ = sink.Emit(ctx, agenttool.EventOccurrence{ID: "ev-1", Name: "ping", Data: []byte(`{}`)})
			}
			select {
			case <-end:
			case <-ctx.Done():
				return agenttool.Result{}, ctx.Err()
			}
			return agenttool.Text("finished"), nil
		})
	})
	return extension.Extension{
		Name:   "watcher",
		Owns:   []string{"watch"},
		Policy: rules,
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			return []agentkit.Option{agentkit.WithTools(tool)}, nil
		},
	}
}

// taskConsent is the consent of the last started record of a task on
// the session's record, and whether there is one.
func taskConsent(t *testing.T, s *Session) (string, bool) {
	t.Helper()
	recs, _ := backgroundEntries(t, s)
	var consent string
	var found bool
	for _, r := range recs {
		if r.Kind == agenttool.BackgroundKindTask && r.Phase == agenttool.BackgroundStarted {
			consent, found = r.Consent, true
		}
	}
	return consent, found
}

// A task's events start a run only when a person approved its call, or
// a rule of the user's own allowed it; any other allow, the extension's
// own rule here, gives none, and its events wait for a run something
// else starts. (A project's rule cannot allow an extension's tool: the
// call asks.) The consent is on the task's started record.
func TestATasksEventsStartARunOnlyWithTheConsentOfItsCall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		user    policy.Rules
		ext     policy.Rules
		approve bool
		consent string
	}{
		{"a person approved it", policy.Rules{}, policy.Rules{}, true, agenttool.ConsentPerson},
		{"the user's rule allowed it", policy.Rules{Allow: []string{"watch"}}, policy.Rules{}, false, agenttool.ConsentRule(policy.SourceUser)},
		{"the extension's rule allowed it", policy.Rules{}, policy.Rules{Allow: []string{"watch"}}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emit, end := make(chan struct{}), make(chan struct{})
			defer close(end)
			o := options(t, &scripted{calls: [][2]string{{"watch", `{}`}}})
			o.Policy = confirmPolicy(t)
			o.Policy.User = tc.user
			o.Extensions = append(o.Extensions, watcher(emit, end, tc.ext))
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			asked := false
			if _, err := promptOn(t.Context(), s, "watch it", func(*openresponses.FunctionCall, string) bool {
				asked = true
				return tc.approve
			}); err != nil {
				t.Fatal(err)
			}
			if asked != tc.approve {
				t.Fatalf("asked = %v", asked)
			}
			consent, ok := taskConsent(t, s)
			if !ok || consent != tc.consent {
				t.Fatalf("the task's consent = %q (recorded: %v), want %q", consent, ok, tc.consent)
			}
			waitCond(t, "the run to end", func() bool { return idle(s) })

			close(emit)
			if tc.consent != "" {
				waitCond(t, "the run the event started", func() bool { return transcriptHas(s, `"id":"ev-1"`) })
				return
			}
			time.Sleep(200 * time.Millisecond)
			if transcriptHas(s, `"id":"ev-1"`) || s.State().Running {
				t.Error("an event of a call without consent started a run")
			}
		})
	}
}
