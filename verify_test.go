package dax

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/policy"
)

// TestSessionsVerifyChecksCompactions: the request a summary was written to is
// checked as a response's is, and one that v0.0.113 recorded, which held no such
// request, is said to be uncheckable and fails nothing.
func TestSessionsVerifyChecksCompactions(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		session func(t *testing.T) (root, id string)
		want    string
	}{
		"of v0.0.113": {func(t *testing.T) (string, string) {
			root := filepath.Join(t.TempDir(), "sessions")
			id, err := agent.Import(t.Context(), root, filepath.Join("agent", "testdata", "v0.0.113", "compacted.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			return root, id
		}, "6 response(s), 0 failed, 0 without a request hash; 1 compaction(s), 0 failed, 1 that cannot be checked\n"},
		"of this dax": {func(t *testing.T) (string, string) {
			r := startRig(t, &steps{}, policy.Rules{}, func(o *agent.Options) { o.Compact = 20000 }, nil, false)
			say := func(text string) {
				if _, err := agent.Drive(t.Context(), r.sess, agent.Rules{}, openresponses.UserText(text)); err != nil {
					t.Fatal(err)
				}
			}
			for range 5 {
				say(strings.Repeat("more ", 800))
			}
			if err := r.sess.Compact(t.Context(), ""); err != nil {
				t.Fatal(err)
			}
			say("and now?")
			if err := r.sess.Close(); err != nil {
				t.Fatal(err)
			}
			return r.o.Root, r.sess.ID()
		}, "6 response(s), 0 failed, 0 without a request hash; 1 compaction(s), 0 failed, 0 that cannot be checked\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, id := tc.session(t)
			var out strings.Builder
			if err := runVerify(t.Context(), &out, root, id); err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.want {
				t.Errorf("verify said %q, want %q", out.String(), tc.want)
			}
		})
	}
}
