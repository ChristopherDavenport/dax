package dax

// The folder's pass as each front offers it: a sentence, and the grant it
// names taken back.

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/internal/acp"
	"github.com/ChristopherDavenport/dax/policy"
)

// notes is a folder of files that ask for their names.
func notes(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"a-secret.txt", "b-secret.txt"} {
		p := filepath.Join(dir, "app", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// reads is a run reading one file and then the other.
func reads() *steps {
	return &steps{parent: [][2]string{{"read", `{"path":"app/a-secret.txt"}`}, {"read", `{"path":"app/b-secret.txt"}`}}}
}

const appWords = `reading files named "secret" in app/ and the folders under it`

// In the REPL a folder's pass is offered in words, and a lets the next file
// through.
func TestTheREPLOffersAFolderInWords(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sess, dir := printSession(t, ctx, reads())
	notes(t, dir)
	pr, pw := io.Pipe()
	out := &syncBuf{}
	f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(pr), out: out}
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx, sess) }()
	pw.Write([]byte("go\n"))
	waitIn(t, out, "[y/a/N] (a: allow "+appWords+" for this session)")
	pw.Write([]byte("a\n"))
	waitIn(t, out, "["+appWords+" allowed for this session]")
	deadline := time.Now().Add(patience)
	for !strings.Contains(out.String(), "[done") {
		if time.Now().After(deadline) {
			t.Fatalf("the run never ended:\n%s", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := strings.Count(out.String(), "(a: allow "); n != 1 {
		t.Errorf("offered %d times:\n%s", n, out.String())
	}
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The terminal client's panel shows the words, and its a grants the pass.
func TestTheTUIGrantsAFolder(t *testing.T) {
	t.Parallel()
	r := startTUI(t, reads(), policy.Rules{}, nil)
	notes(t, r.dir)
	r.type_("go\r")
	r.waitOutput(`reading files named`)
	r.waitPanel()
	r.type_("a")
	r.waitOutput("all done")
	if strings.Contains(r.out.String(), "approved once") {
		t.Errorf("the grant was refused:\n%s", r.out.String())
	}
	mark := r.mark()
	r.type_("go\r")
	r.waitOutputSince(mark, "all done")
	if strings.Contains(r.out.String()[mark:], "[y] approve") {
		t.Error("asked again")
	}
	r.quit()
}

// An editor is offered the words in the option's name, and taking it lets the
// next file through.
func TestACPOffersAFolderInWords(t *testing.T) {
	t.Parallel()
	sess, dir := printSession(t, context.Background(), reads())
	notes(t, dir)
	e := startACP(t, sess, dir)
	e.setPermit(func(acp.RequestPermissionRequest) acp.RequestPermissionResponse {
		return acp.RequestPermissionResponse{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: acp.AllowAlways}}
	})
	e.call(acp.MethodInitialize, acp.InitializeRequest{ProtocolVersion: 1})
	var created acp.NewSessionResponse
	json.Unmarshal(e.call(acp.MethodSessionNew, acp.NewSessionRequest{CWD: dir}).Result, &created)
	var res acp.PromptResponse
	json.Unmarshal(e.call(acp.MethodSessionPrompt, acp.PromptRequest{SessionID: created.SessionID, Prompt: []acp.ContentBlock{acp.Text("read them")}}).Result, &res)
	if res.StopReason != acp.StopEndTurn {
		t.Errorf("stop reason %q", res.StopReason)
	}
	asked := e.askedCalls()
	if len(asked) != 1 {
		t.Fatalf("asked %d times, want once: %+v", len(asked), asked)
	}
	var names []string
	for _, o := range asked[0].Options {
		names = append(names, o.Name)
	}
	want := []string{"Allow", "Allow " + appWords + " for this session", "Reject"}
	if !slices.Equal(names, want) {
		t.Errorf("options %q, want %q", names, want)
	}
}

// A folder the person let through is let through for no A2A caller, over the
// served path: not for its own read, and not for its sub-agent's.
func TestAnA2ACallerHasNoneOfAFolderPass(t *testing.T) {
	t.Parallel()
	m := &steps{
		parent: append([][2]string{{"read", `{"path":"app/a-secret.txt"}`}}, viaPeer()...),
		child:  [][2]string{{"read", `{"path":"app/b-secret.txt"}`}},
	}
	rig := startRig(t, m, peerRules, nil, nil, false)
	notes(t, rig.dir)
	ctx := t.Context()
	var offered []string
	grant := agent.Rules{Permit: func(c *openresponses.FunctionCall, _ string) agent.PermitAnswer {
		o := rig.sess.GrantOffer(ctx, c.CallID)
		offered = append(offered, o.Words)
		return agent.PermitAnswer{Allow: true, Grant: agent.GrantSession, Rule: o.Rule}
	}}
	if _, err := driveAnswered(t, ctx, rig.sess, grant, openresponses.UserText("read them")); err != nil {
		t.Fatal(err)
	}
	// The person's own sub-agent read under it, unasked.
	if !slices.Equal(offered, []string{appWords}) || !strings.Contains(m.sawInChild(), "x") {
		t.Fatalf("offered %q, the sub-agent saw %q", offered, m.sawInChild())
	}
	s := serveA2A(t, rig, false, t.TempDir())
	v := &answeringView{}
	v.attach(t, s.rig.sess, agenttool.ActionDecline)
	if _, err := send(t, s.client(aliceToken), say("c1", "read them")); err != nil {
		t.Fatal(err)
	}
	asked := v.questions()
	if len(asked) != 2 || slices.ContainsFunc(asked, func(q string) bool { return !strings.Contains(q, "named:secret") }) {
		t.Errorf("the caller's reads asked %q, want its own and its sub-agent's", asked)
	}
}
