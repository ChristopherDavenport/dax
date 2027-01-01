package dax

// Files an agent of a made workspace sends, held to the asks for their names
// (ext/coding): the path is that workspace's, whatever stands at it here.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// senderRig is a session with a made workspace w, whose files are thereFiles,
// beside the session's own hereFiles, and an agent p in it that may send them.
func senderRig(t *testing.T, hereFiles, thereFiles []string, edit func(*agent.Options)) *spacesRig {
	t.Helper()
	r := newSpacesRig(t, false, edit)
	r.create(t, `{"name":"w"}`)
	for dir, files := range map[string][]string{r.opts.Dir: hereFiles, r.place(t, "w").dir: thereFiles} {
		for _, f := range files {
			path := filepath.Join(dir, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("of "+f+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.run(t, [2]string{"agent_create", `{"name":"p","description":"d","instructions":"SENDER-MARK","workspace":"w","tools":["mcp__w__read","agent_create","agent_send"]}`})
	return r
}

// sends has p send file to an agent of its own, and gives what p was answered
// and the questions the send put to the person.
func (r *spacesRig) sends(t *testing.T, file string) (told string, asked []string) {
	t.Helper()
	sender := &peerModel{steps: []peerStep{
		{name: "agent_create", args: `{"name":"q","description":"d","instructions":"TAKER-MARK","tools":["mcp__w__read"]}`},
		{name: "agent_send", args: `{"agent":"q","input":"look","files":["` + file + `"]}`, wait: "Made the agent q"},
	}}
	r.model.mu.Lock()
	r.model.peers = map[string]*peerModel{"SENDER-MARK": sender, "TAKER-MARK": {}}
	r.model.mu.Unlock()
	before := len(r.why)
	r.run(t, [2]string{"agent_send", `{"agent":"p","input":"go"}`})
	r.model.mu.Lock()
	defer r.model.mu.Unlock()
	if len(sender.outs) != 2 {
		t.Fatalf("the sender made %d calls: %q", len(sender.outs), sender.outs)
	}
	for _, why := range r.why[before:] {
		if strings.Contains(why, "named:secret") {
			asked = append(asked, why)
		}
	}
	return sender.outs[1], asked
}

// A folder of the session's at the same path says nothing of the file sent: it
// is a file there, and asks for its name.
func TestAFileOfAMadeWorkspaceIsNoFolderHere(t *testing.T) {
	t.Parallel()
	r := senderRig(t, []string{"x-secret/notes"}, []string{"x-secret"}, nil)
	if told, asked := r.sends(t, "x-secret"); len(asked) != 1 {
		t.Errorf("the file of w was sent unasked: %q, answered %q", asked, told)
	}
}

// A pass speaks of the session's folder: the file at the same path of a made
// workspace asks on.
func TestNoPassForAFileOfAMadeWorkspace(t *testing.T) {
	t.Parallel()
	r := senderRig(t, []string{"cfg/a-secret", "cfg/x-secret"}, []string{"cfg/x-secret"}, nil)
	r.model.mu.Lock()
	r.model.calls["let"] = [][2]string{{"read", `{"path":"cfg/a-secret"}`}, {"read", `{"path":"cfg/x-secret"}`}}
	r.model.mu.Unlock()
	var offered []string
	if _, err := agent.Drive(t.Context(), r.s, agent.Rules{Permit: func(c *openresponses.FunctionCall, _ string) agent.PermitAnswer {
		o := r.s.GrantOffer(t.Context(), c.CallID)
		offered = append(offered, o.Words)
		return agent.PermitAnswer{Allow: true, Grant: agent.GrantSession, Rule: o.Rule}
	}}, openresponses.UserText("let")); err != nil {
		t.Fatal(err)
	}
	// One question, so the folder here is let through, cfg/x-secret with it.
	if !slices.Equal(offered, []string{`reading files named "secret" in cfg/ and the folders under it`}) {
		t.Fatalf("offered %q", offered)
	}
	if told, asked := r.sends(t, "cfg/x-secret"); len(asked) != 1 {
		t.Errorf("the file of w was sent unasked: %q, answered %q", asked, told)
	}
}

// The mark on a made workspace's file hides its path from no rule of the
// user's.
func TestTheUsersRulesHoldAFileOfAMadeWorkspace(t *testing.T) {
	t.Parallel()
	r := senderRig(t, nil, []string{"notes.txt"}, func(o *agent.Options) { o.Policy.User.Deny = []string{"Read(notes.txt)"} })
	if told, _ := r.sends(t, "notes.txt"); strings.Contains(told, "completed") || !strings.Contains(told, "Read(notes.txt)") && !strings.Contains(told, "read(notes.txt)") {
		t.Errorf("the send was answered %q, want the user's deny", told)
	}
}
