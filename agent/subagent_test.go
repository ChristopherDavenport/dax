package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// subagentEntries are the sub-agent models s's record names in custom
// entries, in order.
func subagentEntries(t *testing.T, s *Session) []string {
	t.Helper()
	var out []string
	sess := s.Kit.Session()
	for _, e := range sess.Path(sess.Leaf()) {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != contextNS {
			continue
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(ce.Data, &data); err != nil {
			t.Fatal(err)
		}
		if raw, has := data[headerSubagentModel]; has {
			var name string
			if err := json.Unmarshal(raw, &name); err != nil {
				t.Fatal(err)
			}
			out = append(out, name)
		}
	}
	return out
}

// The sub-agent model is the session's: its header names the one it
// starts with, a change is a custom entry, and a resumed session goes
// on with the one its record last named, not the config's, unless one
// is named with the resume.
func TestTheSubagentModelIsRecordedAndResumed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// start is the sub-agent model the session starts with, and set
		// what /model subagent then sets ("" leaves it).
		start, set string
		// config and given are the resume's.
		config string
		given  bool
		want   string
		// noted are the sub-agent models the resume itself records.
		noted []string
	}{
		{name: "the header's over the config's", start: "small", config: "configured", want: "small"},
		{name: "the last one set over the header's", start: "small", set: "tiny", config: "configured", want: "tiny"},
		{name: "one named with the resume wins and is recorded", start: "small", set: "tiny", config: "named", given: true, want: "named", noted: []string{"named"}},
		{name: "a session that named none takes the config's and records it", config: "configured", want: "configured", noted: []string{"configured"}},
		{name: "none anywhere", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			o.SubagentModel = tc.start
			a, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := promptOn(ctx, a, "first", nil); err != nil {
				t.Fatal(err)
			}
			if got := recordedSubagentModel(a.Kit.Session(), a.Kit.Session().Leaf()); got != tc.start {
				t.Errorf("the new session's record names %q, want %q", got, tc.start)
			}
			var set []string
			if tc.set != "" {
				if err := a.SetSubagentModel(tc.set); err != nil {
					t.Fatal(err)
				}
				// Setting it again to the same changes and records nothing.
				if err := a.SetSubagentModel(tc.set); err != nil {
					t.Fatal(err)
				}
				set = []string{tc.set}
			}
			if got := subagentEntries(t, a); strings.Join(got, ",") != strings.Join(set, ",") {
				t.Errorf("the record's entries name %q, want %q", got, set)
			}
			id := a.ID()
			a.Close()

			o.SubagentModel, o.SubagentModelGiven = tc.config, tc.given
			s, err := Resume(ctx, o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if got := s.SubagentModel(); got != tc.want {
				t.Errorf("resumed with sub-agent model %q, want %q", got, tc.want)
			}
			if got, want := subagentEntries(t, s), append(set, tc.noted...); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("after the resume the record's entries name %q, want %q", got, want)
			}
		})
	}
}

// Under a cost limit a sub-agent model with no price is refused when it
// is set and when a resume would go on with it, before anything spends.
func TestAnUnpricedSubagentModelIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	o.SubagentModel = "echo"
	a, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, a, "first", nil); err != nil {
		t.Fatal(err)
	}
	if err := a.SetSubagentModel("costly"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetSubagentModel(" "); err == nil {
		t.Error("an empty name was taken for a model")
	}
	id := a.ID()
	a.Close()

	o.MaxCost = 1
	o.Price = func(model string, _ openresponses.Usage) (float64, bool) { return 0, model == "echo" }
	if s, err := Resume(ctx, o, id); err == nil {
		s.Close()
		t.Fatal("resumed with an unpriced sub-agent model under a cost limit")
	} else if !strings.Contains(err.Error(), "no price for model costly") {
		t.Errorf("refused with %v, want the price error naming the recorded sub-agent model", err)
	}
	o.SubagentModel, o.SubagentModelGiven = "echo", true
	s, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetSubagentModel("costly"); err == nil || !strings.Contains(err.Error(), "no price for model costly") {
		t.Errorf("SetSubagentModel to an unpriced model: %v, want the price error", err)
	}
	if got := s.SubagentModel(); got != "echo" {
		t.Errorf("a refused model is in force: %q", got)
	}
}

// /new keeps the sub-agent model /model subagent set, as it keeps the
// main model, and the new session's header names it; a head moved to an
// entry takes the one the branch last named.
func TestTheSubagentModelFollowsANewSessionAndAHeadMove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	o.SubagentModel = "small"
	a, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, a, "first", nil); err != nil {
		t.Fatal(err)
	}
	entry := a.Kit.Session().Leaf()
	if err := a.SetSubagentModel("tiny"); err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, a, "second", nil); err != nil {
		t.Fatal(err)
	}
	if err := a.ContinueFrom(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if got := a.SubagentModel(); got != "small" {
		t.Errorf("after moving the head to before the change: %q, want small", got)
	}
	if err := a.SetSubagentModel("tiny"); err != nil {
		t.Fatal(err)
	}
	b, err := a.Reopen(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	defer b.Close()
	if got := b.SubagentModel(); got != "tiny" {
		t.Errorf("the new session's sub-agent model is %q, want the live tiny", got)
	}
	if _, err := promptOn(ctx, b, "go", nil); err != nil {
		t.Fatal(err)
	}
	if got := recordedSubagentModel(b.Kit.Session(), b.Kit.Session().Leaf()); got != "tiny" {
		t.Errorf("the new session's record names %q, want tiny", got)
	}
}
