package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses/echo"
)

// withEntry is catalogue() with the entry called name replaced by e, or
// left out when e is the zero entry.
func withEntry(name string, e ModelEntry) []ModelEntry {
	out := slices.DeleteFunc(catalogue(), func(c ModelEntry) bool { return c.Name == name })
	if e.Name != "" {
		out = append(out, e)
	}
	return out
}

// A session records the entry and provider it runs on, at its start and
// at each switch, and a resume finds the entry: by its name, else by its
// id, as the catalogue now has it. An entry the catalogue moved to
// another id or provider is taken with a warning; a record no entry
// names, of another provider, is refused. Without a catalogue the
// provider check reads the path, so a switch recorded mid-session
// counts.
func TestAResumeFindsTheRecordedEntryAndProvider(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		models       []ModelEntry
		provider     string
		wantEntry    string
		wantModel    string
		wantProvider string
		refused      []string
	}{
		{name: "the entry switched to, on its provider", models: catalogue(),
			wantEntry: "deep", wantModel: "claude-deep", wantProvider: "anthropic"},
		{name: "an entry renamed is found by its id", models: withEntry("deep", ModelEntry{Name: "deeper", Provider: "anthropic", Model: "claude-deep"}),
			wantEntry: "deeper", wantModel: "claude-deep", wantProvider: "anthropic"},
		{name: "an entry that names another id goes on with it", models: withEntry("deep", ModelEntry{Name: "deep", Provider: "anthropic", Model: "claude-deep-2"}),
			wantEntry: "deep", wantModel: "claude-deep-2", wantProvider: "anthropic"},
		{name: "an entry moved to another provider is warned of, not refused", models: withEntry("deep", ModelEntry{Name: "deep", Provider: "bedrock", Model: "claude-deep"}),
			wantEntry: "deep", wantModel: "claude-deep", wantProvider: "bedrock"},
		{name: "neither name nor id of another provider is refused", models: withEntry("deep", ModelEntry{}),
			refused: []string{"claude-deep", "anthropic", "--model"}},
		{name: "no catalogue: the provider switched to mid-session is refused", provider: "claude-cli",
			refused: []string{"anthropic", "claude-cli", "--model"}},
		{name: "no catalogue: the provider switched to mid-session resumes", provider: "anthropic",
			wantModel: "claude-deep", wantProvider: "anthropic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			o.Models, o.Connections, o.Provider = catalogue(), &fakeConns{}, "claude-cli"
			id := recordOn(t, o, "deep")
			o.Models, o.Provider = tc.models, tc.provider
			if tc.models == nil {
				o.Connections = nil
			}
			s, err := Resume(ctx, o, id)
			if s != nil {
				defer s.Close()
			}
			if tc.refused != nil {
				if err == nil {
					t.Fatalf("resumed on %q under %q", s.Model(), s.ModelProvider())
				}
				for _, want := range tc.refused {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("refused with %v; want it to name %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if s.ModelEntry() != tc.wantEntry || s.Model() != tc.wantModel || s.ModelProvider() != tc.wantProvider {
				t.Errorf("resumed on entry %q model %q provider %q, want %q %q %q",
					s.ModelEntry(), s.Model(), s.ModelProvider(), tc.wantEntry, tc.wantModel, tc.wantProvider)
			}
			// The record now says where the session went on, so the next
			// resume reads it.
			sess := s.Kit.Session()
			if got, got2 := recordedEntryAt(sess, sess.Leaf()), recordedProviderAt(sess, sess.Leaf()); got != tc.wantEntry || got2 != tc.wantProvider {
				t.Errorf("the record names entry %q provider %q, want %q %q", got, got2, tc.wantEntry, tc.wantProvider)
			}
		})
	}
}

// Moving the head to an entry takes the catalogue entry in force there,
// its provider with it.
func TestContinueFromTakesTheEntryRecordedAtTheEntry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	o.Models, o.Connections, o.Provider = catalogue(), &fakeConns{}, "claude-cli"
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var at []string
	for _, entry := range []string{"", "deep", "fast"} {
		if entry != "" {
			if err := s.SetModel(entry); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := promptOn(ctx, s, "on "+entry, nil); err != nil {
			t.Fatal(err)
		}
		at = append(at, s.Kit.Session().Leaf())
	}
	for _, tc := range []struct {
		at                     int
		entry, model, provider string
	}{
		{1, "deep", "claude-deep", "anthropic"},
		{0, "start", "echo", "claude-cli"},
		{2, "fast", "z-ai/glm-fast", "openrouter"},
	} {
		if err := s.ContinueFrom(ctx, at[tc.at]); err != nil {
			t.Fatal(err)
		}
		if s.ModelEntry() != tc.entry || s.Model() != tc.model || s.ModelProvider() != tc.provider {
			t.Errorf("at the %d prompt: entry %q model %q provider %q, want %q %q %q",
				tc.at, s.ModelEntry(), s.Model(), s.ModelProvider(), tc.entry, tc.model, tc.provider)
		}
	}
}
