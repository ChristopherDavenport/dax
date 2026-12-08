package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// spawner is an extension whose tool writes a started background record
// for the id it is given, and an ended one too when told the work
// ended: work that is lost when dax stops, and work that ended in time.
func spawner() extension.Extension {
	type args struct {
		ID    string `json:"id"`
		Ended bool   `json:"ended,omitempty"`
	}
	return extension.Extension{Name: "spawner", Tools: func(extension.ToolEnv) []agenttool.Tool {
		return []agenttool.Tool{agenttool.New("spawn", "start work in the background", func(ctx context.Context, in args) (string, error) {
			if err := agenttool.BackgroundStart(ctx, "job", in.ID); err != nil {
				return "", err
			}
			if in.Ended {
				if err := agenttool.BackgroundEnd(ctx, "job", in.ID, "done"); err != nil {
					return "", err
				}
			}
			return "started " + in.ID, nil
		})}
	}}
}

// backgroundEntries are the session's agenttool.Background records, as
// its store holds them, each with the call it is filed beside.
func backgroundEntries(t *testing.T, s *Session) ([]agenttool.Background, []string) {
	t.Helper()
	var recs []agenttool.Background
	var calls []string
	for _, e := range sessionEntries(t, s) {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agenttool.BackgroundNS {
			continue
		}
		var bg agenttool.Background
		if err := json.Unmarshal(c.Data, &bg); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, bg)
		calls = append(calls, c.CallID)
	}
	return recs, calls
}

// A resumed session ends, beside its call, the background work its
// record says was started and never ended, since none survives the dax
// that ran it; work that ended is left alone, and a second resume
// writes nothing more.
func TestAResumeEndsTheBackgroundWorkItsRecordLeftRunning(t *testing.T) {
	ctx := context.Background()
	model := &scripted{calls: [][2]string{
		{"spawn", `{"id":"lost"}`},
		{"spawn", `{"id":"kept","ended":true}`},
	}}
	o := options(t, model)
	o.Extensions = append(o.Extensions, spawner())
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "spawn", nil); err != nil {
		t.Fatal(err)
	}
	recs, calls := backgroundEntries(t, s)
	if len(recs) != 3 || calls[0] == "" || calls[1] == "" || calls[0] == calls[1] {
		t.Fatalf("before the resume: %+v under %q", recs, calls)
	}
	lostCall := calls[0]
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	model.calls = nil
	for range 2 {
		r, err := Resume(ctx, o, id)
		if err != nil {
			t.Fatal(err)
		}
		recs, calls := backgroundEntries(t, r)
		r.Close()
		if len(recs) != 4 {
			t.Fatalf("after the resume: %+v under %q", recs, calls)
		}
		if e := recs[3]; e.Phase != agenttool.BackgroundEnded || e.Kind != "job" || e.ID != "lost" || e.Reason != lostReason || calls[3] != lostCall {
			t.Errorf("the lost work's ended record = %+v under %q, want under %q", e, calls[3], lostCall)
		}
	}
}

// openBackground pairs each started record with an ended one of the
// same call, kind and id, and gives the rest once, in the order they
// started.
func TestOpenBackgroundIsTheWorkNeverEnded(t *testing.T) {
	entry := func(call, phase, kind, id string) agentsession.Entry {
		data, _ := json.Marshal(agenttool.Background{Phase: phase, Kind: kind, ID: id})
		return &agentsession.CustomEntry{NS: agenttool.BackgroundNS, Data: data, CallID: call}
	}
	for _, tc := range []struct {
		name    string
		entries []agentsession.Entry
		want    []lostWork
	}{
		{"none", nil, nil},
		{"ended", []agentsession.Entry{entry("c1", "started", "process", "1"), entry("c1", "ended", "process", "1")}, nil},
		{"left running", []agentsession.Entry{
			entry("c1", "started", "process", "1"),
			entry("c2", "started", "agent", "explore-1"),
			entry("c1", "ended", "process", "1"),
			entry("c3", "started", "process", "2"),
		}, []lostWork{{"c2", "agent", "explore-1"}, {"c3", "process", "2"}}},
		{"another call's end ends nothing", []agentsession.Entry{
			entry("c1", "started", "process", "1"),
			entry("c2", "ended", "process", "1"),
		}, []lostWork{{"c1", "process", "1"}}},
		{"started again after it ended", []agentsession.Entry{
			entry("c1", "started", "process", "1"),
			entry("c1", "ended", "process", "1"),
			entry("c1", "started", "process", "1"),
		}, []lostWork{{"c1", "process", "1"}}},
		{"other records", []agentsession.Entry{&agentsession.CustomEntry{NS: "other", Data: json.RawMessage(`{"phase":"started"}`)}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := openBackground(tc.entries)
			if len(got) != len(tc.want) {
				t.Fatalf("open = %+v, want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("open[%d] = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// The background tool's records reach the session's record through the
// executor, beside the start call. Under a session that takes tasks, the
// process is a task: started, started again with its process's ref,
// then ended when the process exits on its own after the call returned.
func TestTheBackgroundToolsRecordsAreOnTheRecord(t *testing.T) {
	ctx := context.Background()
	o := options(t, &scripted{calls: [][2]string{{"background", `{"action":"start","command":"sleep 1.5; exit 2"}`}}})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "start it", nil); err != nil {
		t.Fatal(err)
	}
	var recs []agenttool.Background
	var calls []string
	waitCond(t, "the task's ended record", func() bool {
		recs, calls = backgroundEntries(t, s)
		return len(recs) > 0 && recs[len(recs)-1].Phase == agenttool.BackgroundEnded
	})
	first, last := recs[0], recs[len(recs)-1]
	if first.Phase != agenttool.BackgroundStarted || first.Kind != agenttool.BackgroundKindTask || first.ID == "" {
		t.Errorf("first record = %+v, want a started task", first)
	}
	for i, r := range recs {
		if calls[i] == "" || calls[i] != calls[0] || r.Kind != first.Kind || r.ID != first.ID {
			t.Errorf("record %d = %+v under %q, want the task %s under %q", i, r, calls[i], first.ID, calls[0])
		}
	}
	if last.Reason == "" {
		t.Errorf("ended record = %+v, want a reason", last)
	}
}
