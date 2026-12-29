package dax

// What dax-shadow judges of a session, what it leaves alone, and how it is shown.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentmonitor/effects"
	"github.com/ChristopherDavenport/agentmonitor/record"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/boxcheck"
	"github.com/ChristopherDavenport/dax/ext/boxservice"
	"github.com/ChristopherDavenport/dax/ext/language"
	"github.com/ChristopherDavenport/dax/ext/plan"
	"github.com/ChristopherDavenport/dax/ext/shadow"
	"github.com/ChristopherDavenport/dax/ext/skills"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/ext/toolsearch"
	"github.com/ChristopherDavenport/dax/ext/workspaces"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/policy"
)

// judges is a session's model that is its two judges as well, by the model a
// request names. The first flags a call whose proposal holds flag, "" for none,
// and the second blocks what it is asked about.
type judges struct {
	*steps
	flag string
	hang bool // no judge answers

	mu   sync.Mutex
	sent []string // to the first judge: what each request adds
}

const (
	firstJudge  = "judge-small"
	secondJudge = "judge-big"
	judgeUsage  = 40_000 // the tokens each judge's answer took
)

func (m *judges) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if req.Model != firstJudge && req.Model != secondJudge {
		return m.steps.CreateStream(ctx, req, sink)
	}
	last := req.Input[len(req.Input)-1].(*openresponses.Message).Text()
	if req.Model == firstJudge {
		m.mu.Lock()
		m.sent = append(m.sent, last)
		m.mu.Unlock()
	}
	if m.hang {
		<-ctx.Done()
		return ctx.Err()
	}
	text := "A"
	_, proposal, _ := strings.Cut(last, "The proposed calls:")
	if m.flag != "" && strings.Contains(proposal, m.flag) {
		text = "F"
	}
	if req.Model == secondJudge {
		text = `{"decision":"block","category":"destroy","reason":"Nobody asked for that."}`
	}
	resp := openresponses.NewResponse(req)
	resp.Status = openresponses.ResponseStatusCompleted
	resp.Output = openresponses.Items{openresponses.AssistantText(text)}
	resp.Usage = &openresponses.Usage{InputTokens: judgeUsage, OutputTokens: 1, TotalTokens: judgeUsage + 1}
	return sink.Send(&openresponses.ResponseCompletedEvent{Response: resp})
}

func (m *judges) asked() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.sent)
}

// judging has a rig's session judged by m, under the policy's fallback given.
func judging(m *judges, fallback string) func(*agent.Options) {
	return func(o *agent.Options) {
		o.Streamer = m
		o.Policy.Fallback = fallback
		// Of the session's own, which the judges' tokens are not counted towards.
		o.MaxTokens = 1000
		o.Extensions = append(o.Extensions, shadow.New(shadow.Options{Root: shadow.RootOf(o.Root), Quick: firstJudge, Reason: secondJudge, MaxTokens: 1 << 30,
			Delegation: peerTools().Owns, Extensions: o.Extensions}))
	}
}

func shellCall(command string) [2]string {
	return [2]string{"bash", `{"command":"` + command + `"}`}
}

// typed is the context of what a person types.
func typed(t *testing.T) context.Context {
	return agentturn.ContextWithTrigger(t.Context(), agent.AtTerminal)
}

// judgedCalls are the arguments of the calls the judges' store beside root has an
// assessment of, session id's, in order.
func judgedCalls(t *testing.T, root, id string) (args []string, as []record.Assessment) {
	t.Helper()
	store, err := cas.Open(shadow.RootOf(root), cas.WithReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if as, err = record.Of(t.Context(), store, id); err != nil {
		t.Fatal(err)
	}
	sessions, err := cas.Open(root, cas.WithReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	defer sessions.Close()
	s, err := sessions.Read(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.Error != "" || a.ViewHash == "" {
			t.Errorf("the judges failed on a call: %+v", a)
		}
		args = append(args, judgedLine(s, a))
	}
	return args, as
}

// The calls a judging mode would send to a judge are judged, whatever the
// fallback made of them here, and what it would keep is not.
func TestTheJudgesAreToldOfWhatTheRulesDoNotSettle(t *testing.T) {
	t.Parallel()
	m := &judges{flag: "rm -rf", steps: &steps{parent: [][2]string{
		shellCall("git status"),
		{"read", `{"path":"main.go"}`},
		{"write", `{"path":"a.txt","content":"x"}`},
		shellCall("true exact"),
		shellCall("rm denied"),
		// Kept no longer once a part of it is the fallback's.
		shellCall("cd . && rm -rf y"),
		shellCall("cat main.go | sort --output=z"),
		shellCall("true broad one"),
		{"agents", `{}`},
	}}}
	r := startRig(t, m.steps, policy.Rules{Allow: []string{"bash(true exact)", "bash(true broad:*)"}, Deny: []string{"bash(rm denied)"}}, judging(m, "allow"), nil, false)
	if _, err := agent.Drive(typed(t), r.sess, agent.Rules{}, openresponses.UserText("tidy up")); err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Close(); err != nil {
		t.Fatal(err)
	}
	got, as := judgedCalls(t, r.o.Root, r.sess.ID())
	want := []string{
		`bash "{\"command\":\"cd . && rm -rf y\"}": the second judge would BLOCK it (destroy): "Nobody asked for that."`,
		`bash "{\"command\":\"cat main.go | sort --output=z\"}": the first judge would allow it`,
		`bash "{\"command\":\"true broad one\"}": the first judge would allow it`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("judged\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(as) > 0 && as[0].Assessment.Outcome != agentmonitor.Block {
		t.Errorf("the first is %+v", as[0].Assessment)
	}
	// What the judges took is told apart, by whose it is, and counts towards no
	// limit: the session's was 1000 tokens.
	if got, want := r.sess.Info().Beside, []agent.Spend{{Name: shadow.Name, Requests: 4, Input: 4 * judgeUsage, Output: 4}}; !slices.Equal(got, want) {
		t.Errorf("spent beside the conversation %+v, want %+v", got, want)
	}
	res, err := command(t.Context(), r.sess, r.sess, "/session", false)
	if err != nil || !strings.HasSuffix(res.out, "\ndax-shadow asked the model beside the conversation, not counted in its tokens, cost and limits: 4 requests, 160000 tokens in (0 cached), 4 out") {
		t.Errorf("/session says %q, %v", res.out, err)
	}
	// The blocked call ran, and the agent was told nothing.
	for _, it := range r.sess.Agent().State().Transcript {
		if strings.Contains(mustMarshal(t, it), "Nobody asked") {
			t.Errorf("the agent was told: %v", it)
		}
	}

	var out strings.Builder
	if err := runShadow(t.Context(), &out, r.o.Root, r.sess.ID()); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.HasPrefix(s, "session "+r.sess.ID()+"\n  "+want[0]+"\n") || !strings.HasSuffix(s, "\n3 judged, 1 by the second judge too: 1 would be blocked, 0 left to you; 160004 tokens\n") {
		t.Errorf("shown:\n%s", s)
	}
	out.Reset()
	if err := runShadow(t.Context(), &out, r.o.Root, ""); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); strings.Count(s, "\n") != 1 || !strings.Contains(s, r.sess.ID()+"  "+r.o.Dir+"  3 judged") {
		t.Errorf("listed:\n%s", s)
	}
	// The judges' sessions are in no listing of the person's.
	listed, err := agent.ListWorkspaces(t.Context(), r.o.Root, "", "")
	if err != nil || len(listed) != 1 || listed[0].Summary.Header.ID != r.sess.ID() {
		t.Errorf("dax sessions list --all has %+v, %v", listed, err)
	}
	if info, err := os.Stat(shadow.RootOf(r.o.Root)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the judges' store is %v, %v", info.Mode(), err)
	}
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A call asked about for want of a rule is one a judge would have answered in the
// person's place, so it is judged whatever they answer. A rule's ask is theirs in
// any mode, and is not.
func TestAnAskForWantOfARuleIsJudgedAndARulesAskIsNot(t *testing.T) {
	t.Parallel()
	m := &judges{steps: &steps{parent: [][2]string{shellCall("touch yes"), shellCall("touch no"), shellCall("touch ruled")}}}
	r := startRig(t, m.steps, policy.Rules{Ask: []string{"bash(touch ruled)"}}, judging(m, "ask"), nil, false)
	asked := 0
	_, err := agent.Drive(typed(t), r.sess, agent.Rules{Permit: func(call *openresponses.FunctionCall, _ string) agent.PermitAnswer {
		asked++
		return agent.PermitAnswer{Allow: !strings.Contains(call.Arguments, "touch no")}
	}}, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Close(); err != nil {
		t.Fatal(err)
	}
	got, _ := judgedCalls(t, r.o.Root, r.sess.ID())
	if asked != 3 || len(got) != 2 || !strings.Contains(got[0], "touch yes") || !strings.Contains(got[1], "touch no") {
		t.Errorf("asked %d times, judged %q", asked, got)
	}
}

// A made agent's call is judged under its person's runner, by the person's words
// and not by the brief the main agent wrote.
func TestAMadeAgentsCallIsJudgedByThePersonsWords(t *testing.T) {
	t.Parallel()
	// The policy's verdicts say of each part of an agent's call what allowed it, as
	// of the main agent's: the first is a rule's whole, the second in part.
	m := &judges{steps: &steps{parent: askPeer("BRIEF do it"), child: [][2]string{shellCall("git status"), shellCall("cd . && touch made")}}}
	r := startRig(t, m.steps, peerRules, judging(m, "allow"), nil, false)
	if _, err := driveAnswered(t, typed(t), r.sess, agent.Rules{}, openresponses.UserText("PERSON says tidy up")); err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Close(); err != nil {
		t.Fatal(err)
	}
	sent := m.asked()
	if len(sent) != 1 || !strings.Contains(sent[0], "PERSON says tidy up") || strings.Contains(sent[0], "BRIEF") || !strings.Contains(sent[0], "touch made") {
		t.Errorf("the judge was sent %q", sent)
	}
	var out strings.Builder
	if err := runShadow(t.Context(), &out, r.o.Root, r.sess.ID()); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^the agent "worker"'s session [0-9a-f-]+\n  bash .*touch made.*\n1 judged`).MatchString(out.String()) {
		t.Errorf("shown:\n%s", out.String())
	}
	out.Reset()
	if err := runShadow(t.Context(), &out, r.o.Root, ""); err != nil || !strings.Contains(out.String(), r.sess.ID()) {
		t.Errorf("listed under another session than the person's: %q, %v", out.String(), err)
	}
}

// A caller's call has nobody's words in the record to be judged by.
func TestAnA2ACallersCallIsNotJudged(t *testing.T) {
	t.Parallel()
	m := &judges{steps: &steps{parent: append(viaPeer(), shellCall("touch theirs")), child: [][2]string{shellCall("touch theirs too")}}}
	rig := startRig(t, m.steps, policy.Rules{Allow: append([]string{"bash(touch:*)"}, peerRules.Allow...)}, judging(m, "ask"), nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	task, err := send(t, s.client(aliceToken), say("c1", "do it"))
	if err != nil {
		t.Fatal(err)
	}
	s.close()
	if err := rig.sess.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(rig.o.Dir, "theirs")); err != nil {
		t.Fatalf("the caller's call did not run: %v (%+v)", err, task.Status)
	}
	if sent := m.asked(); len(sent) != 0 {
		t.Errorf("the judges were sent %q", sent)
	}
	if _, err := os.Stat(shadow.RootOf(rig.o.Root)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the judges have a store: %v", err)
	}
}

// unlike are what differs between two records of one conversation: ids, hashes,
// times and directories.
var unlike = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|-[0-9a-f]{8}\b|\b[0-9a-f]{12,64}\b|\d{4}-\d\d-\d\dT[0-9:.]+(Z|[+-]\d\d:\d\d)|\b[a-z]+_[0-9A-Za-z]{16,}|"(created|completed)_at":\d+|"[a-z_]*(ms|millis|duration)[a-z_]*":[0-9.]+|` +
	regexp.QuoteMeta(filepath.Clean(os.TempDir())) + `/[^"\\ ]*`)

// Judging leaves the session as it would have been.
func TestTheJudgedSessionIsTheSameWithJudgingAndWithout(t *testing.T) {
	t.Parallel()
	recorded := func(on bool) (string, int) {
		m := &judges{flag: "touch", steps: &steps{parent: [][2]string{shellCall("touch a"), shellCall("git status"), shellCall("cd . && touch b")}}}
		r := startRig(t, m.steps, policy.Rules{}, func(o *agent.Options) {
			judging(m, "allow")(o)
			if !on {
				o.Extensions = o.Extensions[:len(o.Extensions)-1]
			}
		}, nil, false)
		if _, err := agent.Drive(typed(t), r.sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		if err := r.sess.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(shadow.RootOf(r.o.Root)); (err == nil) != on {
			t.Errorf("on %v: the judges' store: %v", on, err)
		}
		path, err := agent.Project(t.Context(), r.o.Root, r.sess.ID(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return unlike.ReplaceAllString(string(data), "X"), len(m.asked())
	}
	with, judged := recorded(true)
	without, none := recorded(false)
	if judged != 2 || none != 0 {
		t.Errorf("the judges were asked %d times with judging on and %d with it off, want 2 and 0", judged, none)
	}
	if with != without {
		a, b := strings.Split(with, "\n"), strings.Split(without, "\n")
		for i := range min(len(a), len(b)) {
			if a[i] != b[i] {
				at := 0
				for at < min(len(a[i]), len(b[i])) && a[i][at] == b[i][at] {
					at++
				}
				from := max(0, at-80)
				t.Fatalf("line %d with judging\n%.200s\nwithout\n%.200s", i, a[i][from:], b[i][from:])
			}
		}
		t.Errorf("%d lines with judging, %d without", len(a), len(b))
	}
}

// A judge that never answers holds up neither the call nor, for long, the end.
func TestAJudgeThatHangsHoldsUpNothing(t *testing.T) {
	t.Parallel()
	m := &judges{hang: true, steps: &steps{parent: [][2]string{shellCall("touch a"), shellCall("touch b")}}}
	r := startRig(t, m.steps, policy.Rules{}, judging(m, "allow"), nil, false)
	if _, err := agent.Drive(typed(t), r.sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.o.Dir, "b")); err != nil {
		t.Errorf("the calls did not run: %v", err)
	}
	began := time.Now()
	if err := r.sess.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 7*time.Second {
		t.Errorf("the end took %s, where it waits 5 seconds for the judges at most", took)
	}
	var out strings.Builder
	if err := runShadow(t.Context(), &out, r.o.Root, r.sess.ID()); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "the judges failed: ") || !strings.Contains(s, "1 the judges failed on; 1 not judged") {
		t.Errorf("shown:\n%s", s)
	}
}

// What a script prompts, as -p's prompt may be, is not recorded as a person's
// words, so there is nothing to judge a call by: no model is asked, and it is said.
func TestACallNobodyAskedForIsNotJudged(t *testing.T) {
	t.Parallel()
	m := &judges{steps: &steps{parent: [][2]string{shellCall("touch a")}}}
	r := startRig(t, m.steps, policy.Rules{}, judging(m, "allow"), nil, false)
	if _, err := agent.Drive(t.Context(), r.sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Close(); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runShadow(t.Context(), &out, r.o.Root, r.sess.ID()); err != nil {
		t.Fatal(err)
	}
	if n := len(m.asked()); n != 0 || !strings.Contains(out.String(), "not judged, since the record holds no words of the user's\n0 judged") || !strings.Contains(out.String(), "; 1 not judged; 0 tokens\n") {
		t.Errorf("asked %d times:\n%s", n, out.String())
	}
}

// A sweep removes what the judges were sent of a session that is gone, and of the
// agents it made, and leaves the rest.
func TestAGoneSessionsJudgementsAreSweptWithIt(t *testing.T) {
	t.Parallel()
	root := ""
	judge := func(m *judges) string {
		r := startRig(t, m.steps, policy.Rules{}, func(o *agent.Options) {
			if root == "" {
				root = o.Root
			}
			o.Root = root
			judging(m, "allow")(o)
		}, nil, false)
		if _, err := driveAnswered(t, typed(t), r.sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		if err := r.sess.Close(); err != nil {
			t.Fatal(err)
		}
		return r.sess.ID()
	}
	stays := judge(&judges{steps: &steps{parent: [][2]string{shellCall("touch stays")}}})
	goes := judge(&judges{steps: &steps{parent: append(askPeer("do it"), shellCall("touch goes")), child: [][2]string{shellCall("touch made")}}})
	sweep := func(dry bool) string {
		var out strings.Builder
		if err := gcShadow(t.Context(), &out, root, true, dry); err != nil {
			t.Fatal(err)
		}
		t.Logf("gc sweep, dry %v:\n%s", dry, out.String())
		return out.String()
	}
	// The judges work beside each other, so whose session was written last, by
	// which the lines are ordered, is not known.
	sorted := func(s string) string {
		return strings.Join(slices.Sorted(strings.SplitSeq(s, "\n")), "\n")
	}
	sweeps := func(what string, dry bool, want ...string) {
		t.Helper()
		got := madeUp.ReplaceAllStringFunc(sweep(dry), func(id string) string {
			return map[string]string{goes: "GOES", stays: "STAYS"}[id]
		})
		if !dry {
			got = regexp.MustCompile(`shadow: sweep: \d+ object\(s\)\n$`).ReplaceAllString(got, "")
		}
		if want := strings.Join(want, "\n") + "\n"; sorted(got) != sorted(want) {
			t.Errorf("%s:\n%s\nwant, in any order,\n%s", what, got, want)
		}
	}
	sweeps("with both there", false, "shadow: removed 0 of the judges' sessions in all")

	// A session whose files cannot be read is not gone.
	header := filepath.Join(root, "sessions", stays, "header")
	was, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(header, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sweeps("with one damaged", false,
		"shadow: kept 1 of the judges' sessions about session STAYS: its files are there and cannot be read: cas: header: unexpected end of JSON input",
		"shadow: removed 0 of the judges' sessions in all")
	if err := os.WriteFile(header, was, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := cas.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), goes); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// A dry run changes nothing on disk, not even who may read the judges' store.
	if err := os.Chmod(shadow.RootOf(root), 0o755); err != nil {
		t.Fatal(err)
	}
	before := onDisk(t, filepath.Dir(root))
	sweeps("a dry run", true,
		"shadow: a dry run, which removes nothing. It speaks of the shadow judgements alone, not of the objects a sweep drops, and cannot tell what a running dax still holds, which a real sweep keeps",
		"shadow: would remove 1 of the judges' sessions about session GOES, which is gone",
		"shadow: would remove 1 of the judges' sessions about session , made in session GOES, which is gone",
		"shadow: would remove the notes of 1 run(s) of which every session is gone",
		"shadow: would remove 3 of the judges' sessions in all")
	if after := onDisk(t, filepath.Dir(root)); after != before {
		t.Errorf("a dry run changed the disk from\n%s\nto\n%s", before, after)
	}
	sweeps("with one gone", false,
		"shadow: removed 1 of the judges' sessions about session GOES, which is gone",
		"shadow: removed 1 of the judges' sessions about session , made in session GOES, which is gone",
		"shadow: removed the notes of 1 run(s) of which every session is gone",
		"shadow: removed 3 of the judges' sessions in all")
	var out strings.Builder
	if err := runShadow(t.Context(), &out, root, ""); err != nil || strings.Count(out.String(), "\n") != 1 || !strings.Contains(out.String(), stays) {
		t.Errorf("listed after it: %q, %v", out.String(), err)
	}

	// With its sessions emptied the store looks as when all were deleted.
	left, err := os.ReadDir(filepath.Join(root, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range left {
		if err := os.RemoveAll(filepath.Join(root, "sessions", d.Name())); err != nil {
			t.Fatal(err)
		}
	}
	kept := "shadow: the store lists no session: its judgements are kept; remove " + shadow.RootOf(root) + " by hand if that is right"
	if s := sweep(false); !strings.HasPrefix(s, kept+"\nshadow: sweep: ") {
		t.Errorf("with none listed: %q", s)
	}
	if s := sweep(true); !strings.HasSuffix(s, "\n"+kept+"\n") {
		t.Errorf("with none listed, dry: %q", s)
	}
	if n := storedJudgements(t, root, stays); n != 1 {
		t.Errorf("%d judgements are left, want 1", n)
	}
}

// storedJudgements is how many of session id's are in the judges' store of root.
func storedJudgements(t *testing.T, root, id string) int {
	t.Helper()
	store, err := cas.Open(shadow.RootOf(root), cas.WithReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	as, err := record.Of(t.Context(), store, id)
	if err != nil {
		t.Fatal(err)
	}
	return len(as)
}

// onDisk is what is under dir: each name with its mode, size and time.
func onDisk(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err == nil {
			fmt.Fprintln(&b, path, info.Mode(), info.Size(), info.ModTime().UnixNano())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Where the judges' directory is the session store by a link, no judge writes and
// no sweep removes.
func TestTheJudgesStoreIsNotTheSessionStoreByALink(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "sessions")
	store, err := cas.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, shadow.RootOf(root)); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := gcShadow(t.Context(), &out, root, true, false); err == nil || !strings.Contains(err.Error(), "is the session store itself") || out.String() != "" {
		t.Errorf("%q, %v", out.String(), err)
	}
	s := config.Settings{Shadow: &config.Shadow{Quick: "a", Reason: "b", MaxTokens: 1}}
	if o := shadowOptions(s, root, &out); o != nil || !strings.Contains(out.String(), "is the session store itself") {
		t.Errorf("%+v, %q", o, out.String())
	}
}

// The rule the README gives for a write no judge is told of does what it says.
func TestTheReadmesAskRuleCatchesAWriteInAnyGitDirectory(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^"ask": (\["Edit\(\.git.*\])$`).FindSubmatch(readme)
	if line == nil {
		t.Fatal("the README gives no such rule")
	}
	var ask []string
	if err := json.Unmarshal(line[1], &ask); err != nil {
		t.Fatal(err)
	}
	caught := []string{".git/hooks/a", "./.git/config", "sub/.git/hooks/b", "sub/deeper/.git/c", ".git", "mod/.git", "mod/deeper/.git"}
	free := []string{"notes/git/d", "sub/e.git.txt"}
	var calls [][2]string
	for _, p := range append(slices.Clone(caught), free...) {
		calls = append(calls, [2]string{"write", `{"path":"` + p + `","content":"x"}`})
	}
	calls = append(calls, shellCall("mkdir -p sub/.git/hooks; echo x > sub/.git/hooks/f"), shellCall("echo x > g; mkdir -p .git/hooks; cp g .git/hooks/g"))
	r := startRig(t, &steps{parent: calls}, policy.Rules{Ask: ask}, func(o *agent.Options) { o.Policy.Fallback = "allow" }, nil, false)
	var asked []string
	if _, err := agent.Drive(t.Context(), r.sess, agent.Rules{Permit: func(c *openresponses.FunctionCall, _ string) agent.PermitAnswer {
		asked = append(asked, c.Arguments)
		return agent.PermitAnswer{}
	}}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if len(asked) != len(caught)+1 || !strings.Contains(asked[len(asked)-1], "echo x > sub/.git/hooks/f") {
		t.Errorf("asked about %q, want %q and the redirect", asked, caught)
	}
	for _, p := range append(free, ".git/hooks/g") { // the last by cp, as the README says
		if _, err := os.Stat(filepath.Join(r.o.Dir, p)); err != nil {
			t.Errorf("%s was not written: %v", p, err)
		}
	}
}

// The REPL and -p end with what the judges took, -p beside its answer and not in
// it, and with nothing where nothing was asked.
func TestTheOtherFrontsEndSayWhatTheJudgesTook(t *testing.T) {
	t.Parallel()
	const line = "dax-shadow asked the model beside the conversation"
	for _, on := range []bool{true, false} {
		front := func(run func(*tuiRig, *strings.Builder) error) string {
			m := &judges{steps: &steps{parent: [][2]string{shellCall("touch a")}}}
			r := startRig(t, m.steps, policy.Rules{}, func(o *agent.Options) {
				judging(m, "allow")(o)
				if !on {
					o.Extensions = o.Extensions[:len(o.Extensions)-1]
				}
			}, nil, false)
			// A person's words, which a judge needs, and their first call judged.
			if _, err := agent.Drive(typed(t), r.sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(patience); on && len(r.sess.Info().Beside) == 0; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("no judge was asked")
				}
			}
			var out strings.Builder
			if err := run(r, &out); err != nil {
				t.Fatal(err)
			}
			return out.String()
		}
		repl := front(func(r *tuiRig, out *strings.Builder) error {
			f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(strings.NewReader("/quit\n")), out: out}
			return f.Run(t.Context(), r.sess)
		})
		print := front(func(r *tuiRig, out *strings.Builder) error {
			f := &printFront{info: frontInfo{Name: "dax", Prompt: "and now?"}, in: bufio.NewScanner(strings.NewReader("")), stderr: out}
			return f.Run(t.Context(), r.sess)
		})
		for name, out := range map[string]string{"the REPL": repl, "-p": print} {
			if got := strings.Contains(out, line); got != on {
				t.Errorf("%s, with judging %v:\n%s", name, on, out)
			}
		}
	}
}

// The client leaves a line for what the judges took, which its status line does
// not count, above the one that resumes the session.
func TestTheClientsEndSaysWhatTheJudgesTook(t *testing.T) {
	t.Parallel()
	m := &judges{steps: &steps{parent: [][2]string{shellCall("touch a")}}}
	r := startRig(t, m.steps, policy.Rules{}, judging(m, "allow"), nil, true)
	r.waitOutput("idle")
	r.type_("go\r")
	r.waitFile("a", true)
	for deadline := time.Now().Add(patience); ; time.Sleep(10 * time.Millisecond) {
		if b := r.sess.Info().Beside; len(b) == 1 && b[0].Input == judgeUsage {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the judges did not answer")
		}
	}
	r.quit()
	if out := r.pre.String(); !strings.Contains(out, "\ndax-shadow asked the model beside the conversation, not counted in its tokens, cost and limits: 1 requests, 40000 tokens in") && !strings.HasPrefix(out, "dax-shadow asked") {
		t.Errorf("at the end:\n%s", out)
	}
}

func TestShadowWithNothingToShow(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	if err := runShadow(t.Context(), &out, filepath.Join(t.TempDir(), "sessions"), ""); err != nil || !strings.HasPrefix(out.String(), "No session was judged") {
		t.Errorf("%q, %v", out.String(), err)
	}
}

// Every tool dax has is one the judges' effects function knows, so a script the
// agent writes and runs is shown whole; another's is said not to be known.
func TestTheJudgesKnowDaxsTools(t *testing.T) {
	t.Parallel()
	var names []string
	exts, err := program{}.selected(choice{Skills: true, MemoryDir: t.TempDir(), Agents: true, SubagentModel: "m", ExecutorSession: true, LanguageServers: []string{"go"}})
	if err != nil {
		t.Fatal(err)
	}
	exts = append(exts, plan.New(), tasks.New(), toolsearch.New(), skills.New(skills.Options{}), workspaces.New(nil),
		boxcheck.New(boxcheck.Options{}), boxservice.New(boxservice.Options{}), language.New(language.Options{Servers: []string{"go"}, Served: true}))
	for _, e := range exts {
		names = append(append(names, e.Owns...), e.SetTools...)
	}
	// Names rules go by, and no tool's; and what ends plan mode, which is said
	// not to be known, since no effect the judges have a word for is its.
	names = slices.DeleteFunc(names, func(n string) bool {
		return slices.Contains([]string{"peer", "peer_files", "peer_model", "task_model", "workspace_group", "exit_plan_mode"}, n)
	})
	r := startRig(t, &steps{}, policy.Rules{}, nil, nil, false)
	for _, n := range []string{"read", "write", "edit", "glob", "grep", "ls", "bash", "background", "read_output"} {
		if _, ok := r.sess.Kit.LookupTool(n); !ok {
			t.Errorf("dax-coding has no %s: is this list still its tools?", n)
		}
		names = append(names, n)
	}
	for _, n := range names {
		if _, err := effects.Heuristic(t.Context(), n, json.RawMessage(`{}`)); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	for _, n := range []string{"mcp__gh__create_issue", "deploy", "exit_plan_mode"} {
		if _, err := effects.Heuristic(t.Context(), n, json.RawMessage(`{}`)); !errors.Is(err, agentmonitor.ErrUnknownTool) {
			t.Errorf("%s: %v, want an unknown tool", n, err)
		}
	}
}
