package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/hooks"
	"github.com/ChristopherDavenport/dax/ext/plan"
	"github.com/ChristopherDavenport/dax/ext/skills"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// leaveWaitingArg has the test binary be a dax that stops with calls
// waiting (leaveWaiting): a stamp a tool's claim makes holds in its
// process alone, so a restart is another process.
const leaveWaitingArg = "leave-waiting"

// waitingOptions is a session under base, on model, with the PreToolUse
// hook base holds, if any.
func waitingOptions(base string, model openresponses.Streamer, user policy.Rules, mode string) Options {
	o := Options{
		Model: "scripted", Streamer: model,
		Dir: filepath.Join(base, "project"), Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		MCPTrustFile: filepath.Join(base, "user", "mcp-trust.json"),
		Extensions:   []extension.Extension{coding.New(0), skills.New(skills.Options{}), plan.New()},
		Policy:       &policy.Settings{Builtin: true, Fallback: "ask", User: user, Mode: mode},
	}
	if hook := filepath.Join(base, "hook.sh"); fileExists(hook) {
		o.Extensions = append(o.Extensions, hooks.New(hooks.Options{PreToolUse: []hooks.Matcher{{Tools: regexp.MustCompile(`.`), Commands: []hooks.Command{{Argv: []string{hook}}}}}}))
	}
	return o
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// leaveWaiting makes the calls base/calls.json holds in one response of a
// new session, in the mode base/mode holds, prints its ID and leaves the
// calls waiting.
func leaveWaiting(base string) error {
	data, err := os.ReadFile(filepath.Join(base, "calls.json"))
	if err != nil {
		return err
	}
	var calls [][2]string
	if err := json.Unmarshal(data, &calls); err != nil {
		return err
	}
	mode, err := os.ReadFile(filepath.Join(base, "mode"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	ctx := context.Background()
	s, err := New(ctx, waitingOptions(base, &together{calls: calls}, policy.Rules{}, string(mode)))
	if err != nil {
		return err
	}
	end, err := s.Prompt(ctx, openresponses.UserText("go"))
	if err != nil {
		return err
	}
	if end.Reason != agentturn.ReasonInputRequired {
		return fmt.Errorf("the run ended %s", end.Reason)
	}
	fmt.Println(s.ID())
	return s.Close()
}

// waitingBase is a project with the files the tests' calls name.
func waitingBase(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	write(t, filepath.Join(base, "project", "notes.txt"), "the notes\n")
	write(t, filepath.Join(base, "project", ".dax", "skills", "greet", "SKILL.md"), "---\nname: greet\ndescription: How to greet.\n---\nSay hello.\n")
	return base
}

// stoppedWaiting runs calls in another process, which stops with them
// waiting, and returns the session's ID.
func stoppedWaiting(t *testing.T, base string, calls [][2]string) string {
	t.Helper()
	data, err := json.Marshal(calls)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(base, "calls.json"), string(data))
	cmd := exec.Command(os.Args[0], leaveWaitingArg, base)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the first process: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// approveAsked resumes s with a person's yes to each call it asks about,
// and returns the names of those.
func approveAsked(t *testing.T, s *Session) []string {
	t.Helper()
	var names []string
	var answers []agentturn.Answer
	for _, p := range HeldPermissions(s) {
		names = append(names, p.Call.Name)
		answers = append(answers, agentturn.Approve(p.Call.CallID).WithBy(agentpolicy.ByHuman))
	}
	if end, err := s.Resume(t.Context(), answers...); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("resume: %+v, %v; want done", end, err)
	}
	return names
}

// waitedOutputs is what the model reads of each call of s, by the tool's name.
func waitedOutputs(s *Session) map[string]string {
	names, out := map[string]string{}, map[string]string{}
	for _, it := range s.State().Transcript {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			names[v.CallID] = v.Name
		case *openresponses.FunctionCallOutput:
			out[names[v.CallID]] += v.Output.String()
		}
	}
	return out
}

const waitedDenied = "The call waited for an answer and did not run. Denied by policy: "

// A session resumed in another process decides its waiting calls by the
// rules of now: what is asked, why, and what an answer runs.
func TestWaitingCallsAfterARestart(t *testing.T) {
	t.Parallel()
	writeA := [2]string{"write", `{"path":"a.txt","content":"a"}`}
	redirect := [2]string{"bash", `{"command":"echo b > b.txt"}`}
	read := [2]string{"read", `{"path":"notes.txt"}`}
	skill := [2]string{"skill", `{"name":"greet"}`}
	for _, tc := range []struct {
		name  string
		calls [][2]string
		user  policy.Rules
		mode  string
		// start is the mode the first process was in, and drive has a
		// prompt go through Drive, as -p's does.
		start string
		drive bool
		// asked are the calls asked about, and why a part of the first's
		// question.
		asked []string
		why   string
		// files are there after; reads is a part of what the model reads of
		// each tool's call, and never a text none of it holds.
		files []string
		reads map[string]string
	}{
		{name: "approved calls carry a stamp of the first process", calls: [][2]string{writeA, redirect},
			asked: []string{"write", "bash"}, files: []string{"a.txt", "b.txt"}},
		{name: "a held read runs", calls: [][2]string{read, writeA},
			asked: []string{"write"}, files: []string{"a.txt"}, reads: map[string]string{"read": "the notes"}},
		{name: "a held read is denied now", calls: [][2]string{read, writeA}, user: policy.Rules{Deny: []string{"read(notes.txt)"}},
			asked: []string{"write"}, files: []string{"a.txt"}, reads: map[string]string{"read": waitedDenied}},
		{name: "a held skill whose file is denied now", calls: [][2]string{skill, writeA}, user: policy.Rules{Deny: []string{"read(.dax/skills/**)"}},
			asked: []string{"write"}, files: []string{"a.txt"}, reads: map[string]string{"skill": waitedDenied}},
		{name: "an asked write is denied now", calls: [][2]string{read, writeA}, user: policy.Rules{Deny: []string{"write"}},
			reads: map[string]string{"write": waitedDenied}},
		{name: "the question is today's", calls: [][2]string{writeA}, user: policy.Rules{Ask: []string{"write(a.txt)"}},
			asked: []string{"write"}, why: "write(a.txt)", files: []string{"a.txt"}},
		{name: "plan mode refuses", calls: [][2]string{read, writeA}, mode: policy.ModePlan,
			reads: map[string]string{"write": waitedDenied}},
		{name: "dontAsk refuses", calls: [][2]string{redirect, read}, mode: policy.ModeDontAsk,
			reads: map[string]string{"bash": waitedDenied, "read": passedOverOutput}},
		{name: "a held write nobody is asked about", calls: [][2]string{writeA, redirect}, start: policy.ModeAcceptEdits, mode: policy.ModeAcceptEdits,
			user: policy.Rules{Deny: []string{"bash"}}, reads: map[string]string{"bash": waitedDenied, "write": passedOverOutput}},
		{name: "a held write nobody is asked about, driven", calls: [][2]string{writeA, redirect}, start: policy.ModeAcceptEdits, mode: policy.ModeAcceptEdits, drive: true,
			user: policy.Rules{Deny: []string{"bash"}}, reads: map[string]string{"bash": waitedDenied, "write": passedOverOutput}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := waitingBase(t)
			write(t, filepath.Join(base, "mode"), tc.start)
			id := stoppedWaiting(t, base, tc.calls)
			model := &oldTaskSeen{}
			s, err := Resume(t.Context(), waitingOptions(base, model, tc.user, tc.mode), id)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var asked []string
			for _, p := range HeldPermissions(s) {
				asked = append(asked, p.Call.Name)
				if tc.why != "" && !strings.Contains(p.Reason, tc.why) {
					t.Errorf("the question is %q, want %q in it", p.Reason, tc.why)
				}
			}
			if !slices.Equal(asked, tc.asked) {
				t.Fatalf("asked about %v, want %v", asked, tc.asked)
			}
			if len(model.inputs) != 0 {
				t.Fatal("opening the session called the model")
			}
			if len(asked) == 0 {
				// Nobody is left to ask, so a prompt goes through.
				end, err := (*agentturn.RunEnd)(nil), error(nil)
				if text := openresponses.UserText("and now?"); tc.drive {
					end, err = Drive(t.Context(), s, Rules{}, text)
				} else {
					end, err = s.Prompt(t.Context(), text)
				}
				if err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("prompt: %+v, %v; want done", end, err)
				}
				said := 0
				for _, it := range model.inputs[len(model.inputs)-1] {
					if m, ok := it.(*openresponses.Message); ok && m.Text() == "and now?" {
						said++
					}
				}
				if said != 1 || len(model.inputs) != 1 {
					t.Errorf("the model reads the prompt %d times in %d requests, want once in one", said, len(model.inputs))
				}
			} else {
				approveAsked(t, s)
			}
			outs := waitedOutputs(s)
			for _, name := range []string{"a.txt", "b.txt"} {
				if got := fileExists(filepath.Join(base, "project", name)); got != slices.Contains(tc.files, name) {
					t.Errorf("%s written: %v; the model reads %q", name, got, outs)
				}
			}
			for name, want := range tc.reads {
				if !strings.Contains(outs[name], want) {
					t.Errorf("the model reads of %s %q, want %q", name, outs[name], want)
				}
			}
		})
	}
}

// "Yes, always" is offered again for the call a restart left waiting, and
// the grant answers the next call it covers.
func TestAlwaysIsOfferedAgainAfterARestart(t *testing.T) {
	t.Parallel()
	for _, kind := range []GrantKind{GrantSession, GrantSaved} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			base := waitingBase(t)
			call := [2]string{"bash", `{"command":"touch c.txt"}`}
			id := stoppedWaiting(t, base, [][2]string{call})
			s, err := Resume(t.Context(), waitingOptions(base, perPrompt{"again": {call}}, policy.Rules{}, ""), id)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var asked, offered []string
			if _, err := Drive(t.Context(), s, grantPermit(s, kind, &asked, &offered), openresponses.UserText("again")); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(offered, []string{"bash(touch c.txt)"}) {
				t.Errorf("offered %q for the %d calls asked about, want the grant once and the next call unasked", offered, len(asked))
			}
		})
	}
}

// With a question open, a switch out of acceptEdits stops the write that
// mode allowed; a trip into plan mode and back leaves the question, and
// plan mode refuses what is approved in it.
func TestAModeSwitchWhileAQuestionIsOpen(t *testing.T) {
	t.Parallel()
	calls := [][2]string{{"write", `{"path":"a.txt","content":"a"}`}, {"bash", `{"command":"echo b > b.txt"}`}}
	for _, tc := range []struct {
		name, start string
		to          []string
		files       []string
		reads       map[string]string
	}{
		{name: "acceptEdits to default", start: policy.ModeAcceptEdits, to: []string{policy.ModeDefault}, files: []string{"b.txt"},
			reads: map[string]string{"write": "The call did not run: it now needs approval. Call it again to ask for approval."}},
		{name: "into plan mode and back", to: []string{policy.ModePlan, policy.ModeDefault}, files: []string{"a.txt", "b.txt"}},
		{name: "approved in plan mode", to: []string{policy.ModePlan}, reads: map[string]string{"write": waitedDenied, "bash": waitedDenied}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := waitingBase(t)
			s, err := New(t.Context(), waitingOptions(base, &together{calls: calls}, policy.Rules{}, tc.start))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if end, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonInputRequired {
				t.Fatalf("prompt: %+v, %v; want input_required", end, err)
			}
			before := len(HeldPermissions(s))
			for _, mode := range tc.to {
				if _, err := s.SetMode(t.Context(), mode); err != nil {
					t.Fatal(err)
				}
			}
			if asked := approveAsked(t, s); len(asked) != before {
				t.Errorf("asked about %v after the switch, %d calls before it", asked, before)
			}
			outs := waitedOutputs(s)
			for _, name := range []string{"a.txt", "b.txt"} {
				if got := fileExists(filepath.Join(base, "project", name)); got != slices.Contains(tc.files, name) {
					t.Errorf("%s written: %v; the model reads %q", name, got, outs)
				}
			}
			for name, want := range tc.reads {
				if !strings.Contains(outs[name], want) {
					t.Errorf("the model reads of %s %q, want %q", name, outs[name], want)
				}
			}
		})
	}
}

// hookRuns is how often base's PreToolUse hook was run for each command.
func hookRuns(t *testing.T, base string) map[string]int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(base, "runs"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	runs := map[string]int{}
	for _, m := range regexp.MustCompile(`touch \w+`).FindAllString(string(data), -1) {
		runs[m]++
	}
	return runs
}

// countingHook gives base a PreToolUse hook that notes each call it is run
// for, and, once base/slow is there, waits for base/go before it answers.
func countingHook(t *testing.T, base string) {
	t.Helper()
	write(t, filepath.Join(base, "hook.sh"), `#!/bin/sh
grep -o 'touch [a-z]*' >> '`+base+`/runs'
if [ -e '`+base+`/slow' ]; then
	touch '`+base+`/waits'
	while [ ! -e '`+base+`/go' ]; do sleep 0.01; done
fi
exit 0
`)
	if err := os.Chmod(filepath.Join(base, "hook.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A user's PreToolUse hook, which may do more than judge, runs once for a
// call in a process, however often the policy decides it: when the answer
// is a grant, when the mode changes while the call waits, and when the
// rules change while the hook itself is asked. A restart runs it again for
// a call still waiting, as the session opens.
func TestAHookRunsOnceForACall(t *testing.T) {
	t.Parallel()
	calls := [][2]string{{"bash", `{"command":"touch one"}`}, {"bash", `{"command":"touch two"}`}}
	both := func(n int) map[string]int { return map[string]int{"touch one": n, "touch two": n} }
	permit := func(kind GrantKind) func(*testing.T, string, *Session) {
		return func(t *testing.T, _ string, s *Session) {
			var asked, offered []string
			if _, err := Drive(t.Context(), s, grantPermit(s, kind, &asked, &offered), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if len(asked) == 0 {
				t.Error("nothing was asked about")
			}
		}
	}
	waits := func(t *testing.T, s *Session) {
		if end, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonInputRequired {
			t.Fatalf("prompt: %+v, %v; want input_required", end, err)
		}
	}
	// during has change made while the hook is asked about the first call.
	during := func(change func(*testing.T, *Session)) func(*testing.T, string, *Session) {
		return func(t *testing.T, base string, s *Session) {
			write(t, filepath.Join(base, "slow"), "")
			done := make(chan struct{})
			go func() { defer close(done); waits(t, s) }()
			for !fileExists(filepath.Join(base, "waits")) {
				time.Sleep(time.Millisecond)
			}
			change(t, s)
			write(t, filepath.Join(base, "go"), "")
			<-done
			approveAsked(t, s)
		}
	}
	for _, tc := range []struct {
		name string
		run  func(*testing.T, string, *Session)
	}{
		{"yes, once", permit(GrantOnce)},
		{"yes, always for the session", permit(GrantSession)},
		{"yes, always for the project", permit(GrantSaved)},
		{"a mode switch while it waits", func(t *testing.T, _ string, s *Session) {
			waits(t, s)
			for _, mode := range []string{policy.ModePlan, policy.ModeAcceptEdits} {
				if _, err := s.SetMode(t.Context(), mode); err != nil {
					t.Fatal(err)
				}
			}
			approveAsked(t, s)
		}},
		{"a mode switch while the hook is asked", during(func(t *testing.T, s *Session) {
			if later, err := s.SetMode(t.Context(), policy.ModeAcceptEdits); err != nil || !later {
				t.Errorf("SetMode: %v, %v; want it to wait for the turn", later, err)
			}
		})},
		{"a grant while the hook is asked", during(func(t *testing.T, s *Session) {
			if err := s.grantSession(t.Context(), "bash(touch one)"); err != nil {
				t.Error(err)
			}
		})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := waitingBase(t)
			countingHook(t, base)
			s, err := New(t.Context(), waitingOptions(base, &together{calls: calls}, policy.Rules{}, ""))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			tc.run(t, base, s)
			if runs := hookRuns(t, base); !maps.Equal(runs, both(1)) {
				t.Errorf("the hook ran %v, want once for each call", runs)
			}
			for _, name := range []string{"one", "two"} {
				if !fileExists(filepath.Join(base, "project", name)) {
					t.Errorf("touch %s did not run: %q", name, waitedOutputs(s))
				}
			}
		})
	}
	t.Run("a restart", func(t *testing.T) {
		t.Parallel()
		base := waitingBase(t)
		countingHook(t, base)
		id := stoppedWaiting(t, base, calls)
		if runs := hookRuns(t, base); !maps.Equal(runs, both(1)) {
			t.Fatalf("the first process ran the hook %v", runs)
		}
		s, err := Resume(t.Context(), waitingOptions(base, &oldTaskSeen{}, policy.Rules{}, ""), id)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		opened := hookRuns(t, base)
		approveAsked(t, s)
		if runs := hookRuns(t, base); !maps.Equal(opened, both(2)) || !maps.Equal(runs, both(2)) {
			t.Errorf("the hook ran %v once the session was open and %v in all, want once more for each call, as it opens", opened, runs)
		}
	})
}

// A grant made while the policy decides a call has it decide the call
// again, and ask the extensions' hooks again; the user's hook, which waits
// here while the grant is made, keeps its word and is not run twice.
func TestACallDecidedAgainRunsAUsersHookOnce(t *testing.T) {
	t.Parallel()
	base := waitingBase(t)
	countingHook(t, base)
	write(t, filepath.Join(base, "slow"), "")
	o := waitingOptions(base, &together{calls: [][2]string{{"bash", `{"command":"touch one"}`}}}, policy.Rules{Allow: []string{"bash(touch one)"}}, "")
	var decided atomic.Int64
	o.Extensions = append(o.Extensions, extension.Extension{Name: "counter", PolicyHooks: func(extension.Env) (extension.PolicyHooks, error) {
		return extension.PolicyHooks{Decide: func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			decided.Add(1)
			return nil, nil
		}}, nil
	}})
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	done := make(chan error, 1)
	go func() {
		end, err := s.Prompt(t.Context(), openresponses.UserText("go"))
		if err == nil && end.Reason != agentturn.ReasonDone {
			err = fmt.Errorf("the run ended %s", end.Reason)
		}
		done <- err
	}()
	for !fileExists(filepath.Join(base, "waits")) {
		time.Sleep(time.Millisecond)
	}
	if err := s.grantSession(t.Context(), "bash(touch two)"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(base, "go"), "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if runs := hookRuns(t, base); decided.Load() != 2 || runs["touch one"] != 1 {
		t.Errorf("the call was decided %d times and the user's hook ran %v, want 2 and once", decided.Load(), runs)
	}
}
