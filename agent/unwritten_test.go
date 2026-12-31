package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/cutcall"
	"github.com/ChristopherDavenport/dax/policy"
)

// diesAt is a store that takes nothing from the first entry at picks on, as
// one whose dax was killed as it wrote it.
type diesAt struct {
	agentsession.Store
	at   func(agentsession.Entry) bool
	dead atomic.Bool
}

func (d *diesAt) Append(ctx context.Context, id string, e agentsession.Entry) (string, error) {
	// Sessions of one store are written to at once.
	if d.dead.Load() || d.at(e) {
		d.dead.Store(true)
		return "", errors.New("killed")
	}
	return d.Store.Append(ctx, id, e)
}

func anOutput(e agentsession.Entry) bool {
	it, ok := e.(*agentsession.ItemEntry)
	if !ok {
		return false
	}
	_, ok = it.Item.(*openresponses.FunctionCallOutput)
	return ok
}

// killedAt has a dax under rules make one bash call, which permit answers
// where it is asked, and be killed as it writes the entry at picks; and
// resumes the session.
func killedAt(t *testing.T, rules *policy.Settings, permit PermitAnswer, at func(agentsession.Entry) bool) *Session {
	t.Helper()
	model := &scripted{calls: [][2]string{{"bash", `{"command":"echo hi"}`}}}
	o := options(t, model)
	o.Policy = rules
	store := agentsession.NewMemoryStore()
	o.Root, o.Store = "", &diesAt{Store: store, at: at}
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Drive(t.Context(), s, Rules{Permit: func(*openresponses.FunctionCall, string) PermitAnswer {
		return permit
	}}, openresponses.UserText("go"))
	if err == nil {
		t.Fatal("the run ran to its end, so nothing is tested")
	}
	_ = s.Close()
	o.Store, model.calls = store, nil
	r, err := Resume(t.Context(), o, s.ID())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// readOfCall is the output the model has of the session's one call.
func readOfCall(t *testing.T, s *Session) *openresponses.FunctionCallOutput {
	t.Helper()
	i := slices.IndexFunc(s.State().Transcript, func(it openresponses.Item) bool {
		_, ok := it.(*openresponses.FunctionCallOutput)
		return ok
	})
	if i < 0 {
		t.Fatal("the model has no output of the call")
	}
	return s.State().Transcript[i].(*openresponses.FunctionCallOutput)
}

// A refusal whose output a stop left unwritten is read as a refusal on the
// resume, with the reason the record holds, and not as a call nobody can
// account for.
func TestARefusalAStopLeftUnwrittenIsReadAsOne(t *testing.T) {
	t.Parallel()
	denied := &policy.Settings{Builtin: true, User: policy.Rules{Deny: []string{"bash"}}}
	for name, tc := range map[string]struct {
		rules  *policy.Settings
		permit PermitAnswer
		why    []string
	}{
		"a rule":                 {rules: denied, why: []string{"denied by bash"}},
		"a person":               {why: []string{"the user denied this call", policy.NoWorkAround}},
		"a person, with a note":  {permit: PermitAnswer{Note: "too risky"}, why: []string{"the user denied this call", "Reason: too risky"}},
		"a person who stops too": {permit: PermitAnswer{Note: "too risky", Stop: true}, why: []string{"Reason: too risky"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rules := tc.rules
			if rules == nil {
				rules = confirmPolicy(t)
			}
			r := killedAt(t, rules, tc.permit, anOutput)
			if _, err := r.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
				t.Fatal(err)
			}
			out := readOfCall(t, r)
			want := append([]string{"Error: this call was refused and did not run: "}, tc.why...)
			for _, w := range want {
				if !strings.Contains(out.Output.Text, w) {
					t.Errorf("the model reads %q, want it to hold %q", out.Output.Text, w)
				}
			}
			if !openresponses.ItemIsError(out) || strings.Count(out.Output.Text, "Error:") != 1 {
				t.Errorf("the model reads %q, error %v, want one error", out.Output.Text, openresponses.ItemIsError(out))
			}
		})
	}
}

// An approval a stop left off the record was not given: the call is still
// held, and the person is asked again. One on the record, and no further, did
// not run. In neither is the model told that the user denied it.
func TestAnApprovalAStopCutShortIsNotADenial(t *testing.T) {
	t.Parallel()
	t.Run("not recorded", func(t *testing.T) {
		t.Parallel()
		r := killedAt(t, confirmPolicy(t), PermitAnswer{Allow: true}, func(e agentsession.Entry) bool {
			d, ok := e.(*agentsession.DecisionEntry)
			return ok && d.Verdict == agentsession.VerdictProceed
		})
		if n := len(HeldPermissions(r)); n != 1 {
			t.Fatalf("%d calls wait on the person, want the one", n)
		}
		if _, err := r.Prompt(t.Context(), openresponses.UserText("again")); !errors.Is(err, ErrHeld) {
			t.Errorf("a prompt = %v, want ErrHeld", err)
		}
	})
	t.Run("recorded", func(t *testing.T) {
		t.Parallel()
		r := killedAt(t, confirmPolicy(t), PermitAnswer{Allow: true}, func(e agentsession.Entry) bool {
			_, ok := e.(*agentsession.DispatchEntry)
			return ok
		})
		if _, err := r.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
			t.Fatal(err)
		}
		if got := readOfCall(t, r).Output.Text; got != cutcall.NeverRan {
			t.Errorf("the model reads %q, want %q", got, cutcall.NeverRan)
		}
	})
}
