package agent

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/ext/plan"
	"github.com/ChristopherDavenport/dax/policy"
)

// warnBuf collects the warnings CaptureWarnings sends it, from any
// goroutine.
type warnBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *warnBuf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *warnBuf) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// Two entries may name one model id on one connection (an entry per
// effort). The session starts on the entry Options.ModelEntry names,
// records that one in its header, and /new keeps the entry the person
// switched to by its name, not the first entry with its id.
func TestTwoEntriesOfOneIDKeepTheirNames(t *testing.T) {
	t.Parallel()
	twins := append(catalogue(), ModelEntry{Name: "start-max", Provider: "claude-cli", Model: "echo", Effort: "high"})
	for _, tc := range []struct {
		name, start, switchTo, want string
	}{
		{"the start entry is the one named, not the first with its id", "start-max", "", "start-max"},
		{"/new keeps the entry switched to", "start", "start-max", "start-max"},
		{"/new keeps the first entry switched back to", "start-max", "start", "start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			o.Models, o.Connections, o.Provider, o.ModelEntry = twins, &fakeConns{}, "claude-cli", tc.start
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if raw, _ := member(s.Kit.Session().Header(), headerModelEntry); string(raw) != `"`+tc.start+`"` {
				t.Errorf("header entry %s, want %q", raw, tc.start)
			}
			if tc.switchTo != "" {
				if err := s.SetModel(tc.switchTo); err != nil {
					t.Fatal(err)
				}
			}
			if s.ModelEntry() != tc.want {
				t.Errorf("entry %q, want %q", s.ModelEntry(), tc.want)
			}
			n, err := s.Reopen(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			defer n.Close()
			if n.ModelEntry() != tc.want || n.Model() != "echo" {
				t.Errorf("after /new: entry %q model %q, want %q echo", n.ModelEntry(), n.Model(), tc.want)
			}
		})
	}
}

// plan_model and act_model share only the start entry's connection, so
// after a /model to another provider plan mode keeps the live model and
// says so once, and on the start's provider moves to plan_model.
func TestPlanModeKeepsAModelOnAnotherProvider(t *testing.T) {
	for _, tc := range []struct {
		name, switchTo, want, warned string
	}{
		{"on the start's provider plan mode moves to plan_model", "", "echo-plan", ""},
		{"after /model to another provider plan mode keeps it", "fast", "z-ai/glm-fast",
			"dax: plan mode keeps model fast: plan_model plan is on claude-cli, the session is on openrouter\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			o.Models = append(catalogue(), ModelEntry{Name: "plan", Provider: "claude-cli", Model: "echo-plan"})
			o.Connections, o.Provider = &fakeConns{}, "claude-cli"
			o.Policy = confirmPolicy(t)
			o.Extensions = append(slices.Clone(o.Extensions), plan.New())
			o.PlanModel = "plan"
			var w warnBuf
			defer CaptureWarnings(&w)()
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if tc.switchTo != "" {
				if err := s.SetModel(tc.switchTo); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.SetMode(ctx, policy.ModePlan); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := promptOn(ctx, s, "plan", nil); err != nil {
					t.Fatal(err)
				}
			}
			if s.Model() != tc.want {
				t.Errorf("plan mode runs %q, want %q", s.Model(), tc.want)
			}
			if got := w.String(); got != tc.warned {
				t.Errorf("warned %q, want %q", got, tc.warned)
			}
		})
	}
}

// A switch with no run after it is resumed: its model id is recorded
// with its entry, before the kit records it at a run, so the resume
// takes the switched model with no warning of an entry moved.
func TestAResumeAfterASwitchWithNoRunTakesTheSwitch(t *testing.T) {
	for _, tc := range []struct {
		name, to, entry, model, provider string
	}{
		{"an entry", "deep", "deep", "claude-deep", "anthropic"},
		{"a raw id", "sonnet-raw", "", "sonnet-raw", "claude-cli"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			o.Models, o.Connections, o.Provider = catalogue(), &fakeConns{}, "claude-cli"
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := promptOn(ctx, s, "first", nil); err != nil {
				t.Fatal(err)
			}
			if err := s.SetModel(tc.to); err != nil {
				t.Fatal(err)
			}
			id := s.ID()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			var w warnBuf
			defer CaptureWarnings(&w)()
			r, err := Resume(ctx, o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if r.ModelEntry() != tc.entry || r.Model() != tc.model || r.ModelProvider() != tc.provider {
				t.Errorf("resumed on entry %q model %q provider %q, want %q %q %q",
					r.ModelEntry(), r.Model(), r.ModelProvider(), tc.entry, tc.model, tc.provider)
			}
			if got := w.String(); strings.Contains(got, "now names") {
				t.Errorf("warned %q", got)
			}
		})
	}
}
