package agent

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
)

// fakeConns stands in for the provider router: it records each
// Prepare in used and each Bind in bound, fails Prepare of the ids in
// fail, and says only the ids in compacts compact.
type fakeConns struct {
	mu       sync.Mutex
	used     []string
	bound    [][2]string
	fail     map[string]bool
	compacts map[string]bool
}

func (f *fakeConns) Prepare(_ context.Context, model, _ string) error {
	if f.fail[model] {
		return errors.New("model " + model + ": not signed in")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used = append(f.used, model)
	return nil
}

func (f *fakeConns) Bind(model, on string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bound = append(f.bound, [2]string{model, on})
}

func (f *fakeConns) Compacts(_ context.Context, model, _ string) (bool, error) {
	return f.compacts[model], nil
}

// snapshot is what f recorded so far.
func (f *fakeConns) snapshot() (used []string, bound [][2]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.used), slices.Clone(f.bound)
}

func catalogue() []ModelEntry {
	on, off := true, false
	return []ModelEntry{
		{Name: "deep", Provider: "anthropic", Model: "claude-deep", Effort: "high", Think: &on},
		{Name: "fast", Provider: "openrouter", Model: "z-ai/glm-fast", Think: &off},
		{Name: "start", Provider: "claude-cli", Model: "echo"},
	}
}

// With a catalogue, /model takes an entry's name or its id to the
// entry's id under the entry's reasoning; any other name is a raw id
// bound to the connection in force, under the session's reasoning.
func TestSetModelResolvesACatalogueEntry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, model       string
		models            []ModelEntry
		wantID, wantEntry string
		wantProvider      string
		wantEffort        openresponses.ReasoningEffort
		wantUsed          []string
	}{
		{"an entry's name sends its id under its effort and think", "deep", catalogue(), "claude-deep", "deep", "anthropic", "high", []string{"claude-deep"}},
		{"an entry's id is the entry", "z-ai/glm-fast", catalogue(), "z-ai/glm-fast", "fast", "openrouter", "none", []string{"z-ai/glm-fast"}},
		{"an entry setting no reasoning keeps the session's", "start", catalogue(), "echo", "start", "claude-cli", "medium", []string{"echo"}},
		{"a name no entry has is a raw id on the live provider", "sonnet-raw", catalogue(), "sonnet-raw", "", "claude-cli", "medium", []string{"sonnet-raw"}},
		{"no catalogue: the name is the id as before", "deep", nil, "deep", "", "", "medium", []string{"deep"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &scripted{})
			conns := &fakeConns{}
			o.Models, o.Connections = tc.models, conns
			o.Think, o.Effort = true, openresponses.ReasoningEffortMedium
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.SetModel(tc.model); err != nil {
				t.Fatal(err)
			}
			cfg := s.ag.Config()
			if cfg.ModelName != tc.wantID || s.Model() != tc.wantID {
				t.Errorf("request model %q (Model %q), want %q", cfg.ModelName, s.Model(), tc.wantID)
			}
			if cfg.Reasoning.Effort != tc.wantEffort {
				t.Errorf("effort %q, want %q", cfg.Reasoning.Effort, tc.wantEffort)
			}
			if s.ModelEntry() != tc.wantEntry || s.ModelProvider() != tc.wantProvider {
				t.Errorf("entry %q provider %q, want %q %q", s.ModelEntry(), s.ModelProvider(), tc.wantEntry, tc.wantProvider)
			}
			if !slices.Equal(conns.used, tc.wantUsed) {
				t.Errorf("connections used %v, want %v", conns.used, tc.wantUsed)
			}
		})
	}
}

// A switch whose connection cannot be built, or under --compact-server
// to a model whose connection does not compact, is refused and changes
// nothing.
func TestARefusedSwitchChangesNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		server bool
		conns  *fakeConns
		model  string
		want   string
	}{
		{"a failed sign-in is the switch's error", false, &fakeConns{fail: map[string]bool{"claude-deep": true}}, "deep", "not signed in"},
		{"--compact-server refuses a model that does not compact", true, &fakeConns{compacts: map[string]bool{"echo": true}}, "fast", "--compact-server"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &scripted{})
			if tc.server {
				o.Streamer, o.CompactServer, o.Compact = &compactingEcho{}, true, 1000
			}
			o.Models, o.Connections = catalogue(), tc.conns
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			before := s.ag.Config().ModelName
			err = s.SetModel(tc.model)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("SetModel = %v, want an error saying %q", err, tc.want)
			}
			if s.ag.Config().ModelName != before || s.ModelEntry() != "start" || len(tc.conns.used) != 0 {
				t.Errorf("after a refusal: model %q entry %q used %v, want nothing changed", s.ag.Config().ModelName, s.ModelEntry(), tc.conns.used)
			}
		})
	}
	// Under --compact-server a model whose connection compacts is taken.
	o := options(t, &scripted{})
	o.Streamer, o.CompactServer, o.Compact = &compactingEcho{}, true, 1000
	o.Models, o.Connections = catalogue(), &fakeConns{compacts: map[string]bool{"claude-deep": true}}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetModel("deep"); err != nil {
		t.Fatalf("a switch to a compacting model: %v", err)
	}
}

// A switch the agent refuses, as it does while a run is going, leaves
// the routing and the live model as they were: the raw id in force
// stays bound where it was and nothing else is bound.
func TestASwitchTheAgentRefusesChangesNothing(t *testing.T) {
	t.Parallel()
	model := &gated{gate: make(chan struct{})}
	o := options(t, model)
	conns := &fakeConns{}
	o.Models, o.Connections = catalogue(), conns
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetModel("raw-a"); err != nil {
		t.Fatal(err)
	}
	runs := make(chan error, 1)
	go func() {
		_, err := s.ag.Prompt(t.Context(), openresponses.UserText("work"))
		runs <- err
	}()
	waitCond(t, "the run", func() bool { return s.State().Running })
	for _, name := range []string{"deep", "raw-b"} {
		if err := s.SetModel(name); err == nil {
			t.Errorf("SetModel(%s) during a run was taken", name)
		}
	}
	_, bound := conns.snapshot()
	if want := [][2]string{{"raw-a", "echo"}}; !slices.Equal(bound, want) {
		t.Errorf("bound %v, want %v: a refused switch bound an id", bound, want)
	}
	if s.Model() != "raw-a" || s.ag.Config().ModelName != "raw-a" || s.ModelEntry() != "" || s.ModelProvider() != "claude-cli" {
		t.Errorf("after refusals: model %q (config %q) entry %q provider %q, want raw-a on claude-cli", s.Model(), s.ag.Config().ModelName, s.ModelEntry(), s.ModelProvider())
	}
	close(model.gate)
	if err := <-runs; err != nil {
		t.Fatal(err)
	}
}

// What asks for reasoning on the session's behalf, the memory pass say,
// asks with the reasoning in force: after a switch to an entry with an
// effort of its own, the entry's, byte for byte the main agent's.
func TestEnvReasoningFollowsTheLiveEntry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name, model string
		want        openresponses.ReasoningEffort
	}{
		{"an entry's effort", "deep", "high"},
		{"an entry setting none keeps the session's", "start", "medium"},
		{"a raw id keeps the session's", "raw", "medium"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t, &scripted{})
			o.Models, o.Connections = catalogue(), &fakeConns{}
			o.Think, o.Effort = true, openresponses.ReasoningEffortMedium
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.SetModel(tc.model); err != nil {
				t.Fatal(err)
			}
			env := &sessionEnv{s: s}
			main, think := env.Live()
			got, cfg := env.Reasoning(ctx, main, think), s.ag.Config().Reasoning
			if !reflect.DeepEqual(got, cfg) || got.Effort != tc.want {
				t.Errorf("Env.Reasoning = %+v, main agent's %+v, want effort %q in both", got, cfg, tc.want)
			}
		})
	}
}

// Switches of model and of reasoning made at once, as two fronts may,
// are taken one at a time: whatever order they ran in, the agent's
// config is what the live state says.
func TestConcurrentSwitchesLeaveOneConsistentState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{})
	o.Models, o.Connections = catalogue(), &fakeConns{}
	o.Think, o.Effort = true, openresponses.ReasoningEffortMedium
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 20 {
				var err error
				switch (i + j) % 4 {
				case 0:
					err = s.SetModel("deep")
				case 1:
					err = s.SetModel("fast")
				case 2:
					err = s.SetThink(j%2 == 0)
				default:
					err = s.SetModel("raw")
				}
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	cfg, env := s.ag.Config(), &sessionEnv{s: s}
	main, think := env.Live()
	if cfg.ModelName != main {
		t.Fatalf("config model %q, live %q", cfg.ModelName, main)
	}
	if want := env.Reasoning(ctx, main, think); !reflect.DeepEqual(cfg.Reasoning, want) {
		t.Fatalf("config reasoning %+v, live state says %+v", cfg.Reasoning, want)
	}
	if e := s.opts.entry(main); (e == nil) != (s.ModelEntry() == "") || e != nil && e.Name != s.ModelEntry() {
		t.Fatalf("model %q under entry %q", main, s.ModelEntry())
	}
}
