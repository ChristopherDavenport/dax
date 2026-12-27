package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/ext/plan"
	"github.com/ChristopherDavenport/dax/policy"
)

// recordOn records a session under o that ran a prompt on its starting
// model and then, for each of then, moved to that model and ran
// another, and returns its ID.
func recordOn(t *testing.T, o Options, then ...string) string {
	t.Helper()
	ctx := context.Background()
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "first", nil); err != nil {
		t.Fatal(err)
	}
	for _, model := range then {
		if err := s.SetModel(model); err != nil {
			t.Fatal(err)
		}
		if _, err := promptOn(ctx, s, "on "+model, nil); err != nil {
			t.Fatal(err)
		}
	}
	return s.ID()
}

// A resumed session goes on with the model its record last ran, not the
// one the process was configured with; a model named with the resume
// wins, since naming one is how it is changed.
func TestAResumedSessionRunsItsRecordedModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		then   []string
		config string
		given  bool
		want   string
	}{
		{name: "the recorded model over the config's", then: []string{"other"}, config: "configured", want: "other"},
		{name: "the starting model over the config's", config: "configured", want: "echo"},
		{name: "the last of several", then: []string{"other", "third"}, config: "echo", want: "third"},
		{name: "a model named with the resume wins", then: []string{"other"}, config: "named", given: true, want: "named"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			id := recordOn(t, o, tc.then...)
			o.Model, o.ModelGiven = tc.config, tc.given
			s, err := Resume(ctx, o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if got := s.Model(); got != tc.want {
				t.Errorf("resumed on %q, want %q", got, tc.want)
			}
			if got := s.ag.Config().ModelName; got != tc.want {
				t.Errorf("the agent's requests name %q, want %q", got, tc.want)
			}
		})
	}
}

// A session whose record names no model, since it never ran, takes the
// model of the session it is reopened from.
func TestAReopenedSessionWithNoRecordedModelTakesTheLiveOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	a, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetModel("live"); err != nil {
		t.Fatal(err)
	}
	b, err := a.Reopen(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	defer b.Close()
	if got := b.Model(); got != "live" {
		t.Errorf("a new session from /new runs %q, want the live model", got)
	}
}

// The provider is recorded, and a session is not resumed under another:
// its model's name means nothing there. A model named with the resume
// is the way out, and a session recorded before the provider was is
// resumed as before.
func TestASessionIsNotResumedUnderAnotherProvider(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		recorded, under string
		given           bool
		refused         bool
	}{
		{name: "the same provider", recorded: "anthropic", under: "anthropic"},
		{name: "another provider", recorded: "anthropic", under: "gemini", refused: true},
		{name: "another provider, with a model named", recorded: "anthropic", under: "gemini", given: true},
		{name: "recorded before the provider was", under: "gemini"},
		{name: "a host that names no provider", recorded: "anthropic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			o.Provider = tc.recorded
			id := recordOn(t, o)
			o.Provider, o.ModelGiven = tc.under, tc.given
			s, err := Resume(ctx, o, id)
			if s != nil {
				defer s.Close()
			}
			switch {
			case tc.refused && err == nil:
				t.Fatal("resumed under another provider")
			case tc.refused && (!strings.Contains(err.Error(), tc.recorded) || !strings.Contains(err.Error(), tc.under) || !strings.Contains(err.Error(), "--model")):
				t.Errorf("refused with %v; want both providers named and the way out", err)
			case !tc.refused && err != nil:
				t.Fatal(err)
			}
		})
	}
}

// Under a cost limit a resume onto a recorded model with no price is
// refused before anything spends, as a start on one is.
func TestAResumeOntoAnUnpricedModelIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	id := recordOn(t, o, "other")
	o.MaxCost = 1
	o.Price = func(model string, _ openresponses.Usage) (float64, bool) { return 0, model == "echo" }
	if s, err := Resume(ctx, o, id); err == nil {
		s.Close()
		t.Fatal("resumed onto a model with no price under a cost limit")
	} else if !strings.Contains(err.Error(), "no price for model other") {
		t.Errorf("refused with %v, want the price error naming the recorded model", err)
	}
	o.Price = func(string, openresponses.Usage) (float64, bool) { return 0, true }
	s, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

// Plan mode's model is in force only in plan mode. A session recorded
// in plan mode on plan_model goes on with it when resumed in plan mode,
// with the model it replaced to put back, and with the replaced model
// when resumed outside plan mode; a model the person chose in plan mode
// is theirs either way.
func TestAResumedPlanModeSessionPutsBackTheReplacedModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// chosen is a model the person moved to in plan mode, and left
		// says they left plan mode after the run, without another.
		chosen string
		left   bool
		// mode is the mode the session is resumed in.
		mode string
		// want is the model it goes on with, and after the model once
		// plan mode is left.
		want, after string
	}{
		{name: "resumed in plan mode", mode: policy.ModePlan, want: "plan-model", after: "echo"},
		{name: "resumed outside plan mode", mode: policy.ModeDefault, want: "echo"},
		{name: "left plan mode, then closed before a run", left: true, mode: policy.ModeDefault, want: "echo"},
		{name: "the person's choice, in plan mode", chosen: "chosen", mode: policy.ModePlan, want: "plan-model", after: "chosen"},
		{name: "the person's choice, outside plan mode", chosen: "chosen", mode: policy.ModeDefault, want: "chosen"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			o.Policy = confirmPolicy(t)
			o.Extensions = append(slices.Clone(o.Extensions), plan.New())
			o.PlanModel = "plan-model"
			a, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := promptOn(ctx, a, "first", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := a.SetMode(ctx, policy.ModePlan); err != nil {
				t.Fatal(err)
			}
			if tc.chosen != "" {
				if err := a.SetModel(tc.chosen); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := promptOn(ctx, a, "plan it", nil); err != nil {
				t.Fatal(err)
			}
			if tc.left {
				if _, err := a.SetMode(ctx, policy.ModeDefault); err != nil {
					t.Fatal(err)
				}
			}
			id := a.ID()
			a.Close()

			p := *o.Policy
			p.Mode = tc.mode
			o.Policy = &p
			s, err := Resume(ctx, o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if tc.chosen != "" && tc.mode == policy.ModePlan {
				// A resume in plan mode moves to plan_model before its
				// next run, as entering plan mode does, and keeps the
				// person's model to put back.
				if got := s.Model(); got != tc.chosen {
					t.Errorf("resumed on %q, want the person's %q until the next run", got, tc.chosen)
				}
				if _, err := promptOn(ctx, s, "go on", nil); err != nil {
					t.Fatal(err)
				}
			}
			if got := s.Model(); got != tc.want {
				t.Errorf("resumed on %q, want %q", got, tc.want)
			}
			if tc.after == "" {
				return
			}
			if _, err := s.SetMode(ctx, policy.ModeDefault); err != nil {
				t.Fatal(err)
			}
			if got := s.Model(); got != tc.after {
				t.Errorf("after leaving plan mode: %q, want %q put back", got, tc.after)
			}
		})
	}
}

// A head moved to an entry takes the model in force at that entry, as a
// resumed session takes its leaf's.
func TestContinueFromTakesTheModelRecordedAtTheEntry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "first", nil); err != nil {
		t.Fatal(err)
	}
	entry := s.Kit.Session().Leaf()
	if err := s.SetModel("other"); err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "second", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ContinueFrom(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if got := s.Model(); got != "echo" {
		t.Errorf("after moving the head to an entry recorded on echo: %q", got)
	}
}
