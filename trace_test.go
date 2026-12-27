package dax

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// madeUp are the parts of a trace that differ each time: ids and hashes.
var madeUp = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|\b[0-9a-f]{12}\b|\bpeer_\w+_(main|c[0-9a-f]+)`)

func traced(t *testing.T, root, id, entry string) (string, error) {
	t.Helper()
	got, err := tracedAsIs(t, root, id, entry)
	return madeUp.ReplaceAllString(got, "ID"), err
}

func tracedAsIs(t *testing.T, root, id, entry string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := runTrace(t.Context(), &out, root, id, entry)
	return out.String(), err
}

// TestSessionsTrace: the trail back from a session's last answer, as a person
// reads it: from the answer to the agent that wrote what came in, and to the call
// that asked it.
func TestSessionsTrace(t *testing.T) {
	t.Parallel()
	r := startRig(t, &steps{parent: askPeer("look around")}, peerRules, nil, nil, false)
	if _, err := traced(t, r.o.Root, r.sess.ID(), ""); err == nil || !strings.Contains(err.Error(), "holds no answer yet") {
		t.Errorf("a session with no answer: %v", err)
	}
	if _, err := driveAnswered(t, t.Context(), r.sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := tracedAsIs(t, r.o.Root, r.sess.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	holds := func(raw string, wants ...string) {
		t.Helper()
		got := madeUp.ReplaceAllString(raw, "ID")
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("the trace has no %q:\n%s", want, got)
			}
		}
	}
	holds(raw,
		"- session ID: answer ID \"all done\"\n",
		"\n  - late result of agent_send ID written in the agent \"worker\"'s session ID: answer ID \"all done\"\n",
		// Known: Trace takes the line that the work goes on, which the call
		// returned, for words of an agent in another system, though what the same
		// link brought in later was found here. Once it does not, the trail is whole.
		"\nThe trail stops at 1 of 3 steps.\n")
	child := regexp.MustCompile(`"worker"'s session ([0-9a-f-]+):`).FindStringSubmatch(raw)
	if child == nil {
		t.Fatalf("the trace names no session of the agent's:\n%s", raw)
	}
	// From the agent's own side: the message leads to the call that sent it.
	if raw, err = tracedAsIs(t, r.o.Root, child[1], ""); err != nil {
		t.Fatal(err)
	}
	holds(raw, `- message ID sent from session ID: call of agent_send ID "{\"agent\":\"worker\",\"input\":\"look around\"}"`)
}

// TestSessionsTraceSaysWhereItStops: over a session v0.0.112 recorded, which
// linked its agents and named no point; and from an entry a person gives.
func TestSessionsTraceSaysWhereItStops(t *testing.T) {
	t.Parallel()
	root, id := filepath.Join(t.TempDir(), "sessions"), ""
	for _, name := range []string{"scout", "main"} {
		var err error
		if id, err = agent.Import(t.Context(), root, filepath.Join("ext", "a2a", "testdata", "v0.0.112", name+".jsonl")); err != nil {
			t.Fatal(err)
		}
	}
	got, err := traced(t, root, id, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`result of peer_send ID "WORD-painter" from the agent at "http://127.0.0.1:`,
		`context "ID". STOPS: delegated session held in another system`,
		"link ID from the agent \"scout\"'s session ID. STOPS: no point named in the session",
		"The trail stops at 4 of 4 steps.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the trace has no %q:\n%s", want, got)
		}
	}
	// The first entry took nothing in, by its whole id and by its beginning.
	store, err := cas.Open(root, cas.WithReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s, err := store.Open(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	first := s.Entries()[0].Base().ID
	for _, entry := range []string{first, shortEntry(first, 12)} {
		if got, err := traced(t, root, id, entry); err != nil || !strings.Contains(got, "Nothing came in from another agent or session.") {
			t.Errorf("from %s: %v\n%s", entry, err, got)
		}
	}
	for entry, want := range map[string]string{"zzz": "zzz", "sha256:": "names"} {
		if _, err := traced(t, root, id, entry); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("from %q: %v, want an error with %q", entry, err, want)
		}
	}
}
