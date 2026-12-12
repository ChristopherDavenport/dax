package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
)

// fakeConns stands in for the provider router: it records each Use,
// fails Use of the ids in fail, and says only the ids in compacts
// compact.
type fakeConns struct {
	used     []string
	fail     map[string]bool
	compacts map[string]bool
}

func (f *fakeConns) Use(_ context.Context, model string) error {
	if f.fail[model] {
		return errors.New("model " + model + ": not signed in")
	}
	f.used = append(f.used, model)
	return nil
}

func (f *fakeConns) Compacts(_ context.Context, model string) (bool, error) {
	return f.compacts[model], nil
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
// on the live connection, under the session's reasoning.
func TestSetModelResolvesACatalogueEntry(t *testing.T) {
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
