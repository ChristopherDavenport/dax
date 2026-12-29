package boxplace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/maker"
)

// The lifecycle client is a box's client over any Caller, and a connected
// executor is one.
var _ Caller = (*connect.Remote)(nil)

// fakeCaller answers every call with res and err, and records the call and the
// context it was made with. The context's state is read while the call is in
// flight: the lifecycle client cancels its own timeout once the call returns.
type fakeCaller struct {
	res  agenttool.Result
	err  error
	call connect.Call
	ctx  context.Context

	ctxErr      error
	deadline    time.Time
	hasDeadline bool
}

func (f *fakeCaller) Call(ctx context.Context, c connect.Call) (agenttool.Result, error) {
	f.ctx, f.call = ctx, c
	f.ctxErr = ctx.Err()
	f.deadline, f.hasDeadline = ctx.Deadline()
	return f.res, f.err
}

// fakeTask is a task answer. The lifecycle client only checks that one is there.
type fakeTask struct{ agenttool.Task }

// recordedFailure is the failure record a box's error result carries, in
// maker's namespace, with the partial result beside the error.
type recordedFailure struct {
	Partial json.RawMessage `json:"partial,omitempty"`
}

func (recordedFailure) RecordNS() string { return maker.RecordNS }

// answer is the text result of v as JSON, the way the box answers.
func answer(t *testing.T, v any) agenttool.Result {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return agenttool.Text(string(b))
}

// failedWith is an error result whose record carries partial.
func failedWith(t *testing.T, partial any) agenttool.Result {
	t.Helper()
	b, err := json.Marshal(partial)
	if err != nil {
		t.Fatal(err)
	}
	res := agenttool.Text("the tool failed")
	res.Details = recordedFailure{Partial: b}
	return res
}

// expectInline fails the test when the call's context carries a task store:
// the lifecycle client runs its calls inline.
func expectInline(t *testing.T, f *fakeCaller) {
	t.Helper()
	if _, ok := agenttool.TasksFrom(f.ctx); ok {
		t.Error("the call's context carries a task store; a lifecycle call must run inline")
	}
}

func TestLifecycleMake(t *testing.T) {
	made := agentworkspace.Made{ID: "place-1", Workdir: "/work", Persistent: true}
	for _, tc := range []struct {
		name      string
		mode      agentworkspace.MakeMode
		persist   bool
		res       agenttool.Result
		err       error
		wantArgs  string
		want      agentworkspace.Made
		wantFound bool
		wantErr   string
	}{
		{
			name:     "the answer's made",
			mode:     agentworkspace.ModeRW,
			persist:  true,
			res:      answer(t, map[string]any{"made": made}),
			wantArgs: fmt.Sprintf(`{"mode":%q,"persistent":true}`, agentworkspace.ModeRW),
			want:     made,
		},
		{
			name:     "the defaults are not sent",
			res:      answer(t, map[string]any{"made": made}),
			wantArgs: `{}`,
			want:     made,
		},
		{
			name:      "a found place is found",
			persist:   true,
			res:       answer(t, map[string]any{"made": made, "found": true}),
			want:      made,
			wantFound: true,
		},
		{
			name:    "found false is made",
			persist: true,
			res:     answer(t, map[string]any{"made": made, "found": false}),
			want:    made,
		},
		{
			name:    "a failure's partial is the place it left behind",
			res:     failedWith(t, made),
			err:     errors.New("docker run failed"),
			want:    made,
			wantErr: "docker run failed",
		},
		{
			name:    "a failure with no record has no partial",
			res:     agenttool.Text("make refused"),
			err:     errors.New("make refused"),
			wantErr: "make refused",
		},
		{
			name:    "a task answer is an error",
			res:     agenttool.Result{Task: fakeTask{}},
			wantErr: "ran as a task",
		},
		{
			name:    "an answer that is not the result",
			res:     agenttool.Text("not json"),
			wantErr: "is not its result",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeCaller{res: tc.res, err: tc.err}
			got, found, err := NewLifecycle(f).Make(context.Background(), tc.mode, tc.persist, nil)
			expectInline(t, f)
			if f.call.Tool != "make" {
				t.Errorf("tool = %q, want make", f.call.Tool)
			}
			if tc.wantArgs != "" && string(f.call.Args) != tc.wantArgs {
				t.Errorf("args = %s, want %s", f.call.Args, tc.wantArgs)
			}
			checkErr(t, err, tc.wantErr)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Make = %+v, want %+v", got, tc.want)
			}
			if found != tc.wantFound {
				t.Errorf("Make found = %v, want %v", found, tc.wantFound)
			}
		})
	}
}

func TestLifecycleReturnAndAbandon(t *testing.T) {
	back := agentworkspace.Returned{Repos: []agentworkspace.ReturnedRepo{{Path: "app", Branch: "workspace/x/main", Head: "abc", Commits: 2}}}
	for _, tc := range []struct {
		name    string
		end     func(*Lifecycle, context.Context) (agentworkspace.Returned, error)
		tool    string
		res     agenttool.Result
		err     error
		want    agentworkspace.Returned
		wantErr string
	}{
		{
			name: "return's answer",
			end:  (*Lifecycle).Return,
			tool: "return",
			res:  answer(t, back),
			want: back,
		},
		{
			name: "abandon's answer",
			end:  (*Lifecycle).Abandon,
			tool: "abandon",
			res:  answer(t, back),
			want: back,
		},
		{
			name:    "return's partial beside its error",
			end:     (*Lifecycle).Return,
			tool:    "return",
			res:     failedWith(t, agentworkspace.Returned{Notes: []string{"kept"}}),
			err:     errors.New("app not landed"),
			want:    agentworkspace.Returned{Notes: []string{"kept"}},
			wantErr: "app not landed",
		},
		{
			name:    "return as a task is an error",
			end:     (*Lifecycle).Return,
			tool:    "return",
			res:     agenttool.Result{Task: fakeTask{}},
			wantErr: "ran as a task",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeCaller{res: tc.res, err: tc.err}
			got, err := tc.end(NewLifecycle(f), context.Background())
			expectInline(t, f)
			if f.call.Tool != tc.tool {
				t.Errorf("tool = %q, want %q", f.call.Tool, tc.tool)
			}
			checkErr(t, err, tc.wantErr)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("result = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestEndIsNotCutByTheCallersCancel: what ends a place or moves its work, called with
// the harness's turn cancelled, still runs, under the return timeout.
func TestEndIsNotCutByTheCallersCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, call := range map[string]func(*Lifecycle) error{
		"return": func(l *Lifecycle) error { _, err := l.Return(ctx); return err },
		"bring":  func(l *Lifecycle) error { _, err := l.Bring(ctx, "0123456789ab", "x"); return err },
		"land":   func(l *Lifecycle) error { _, err := l.Land(ctx, "0123456789ab"); return err },
		"drop":   func(l *Lifecycle) error { return l.Drop(ctx, "0123456789ab") },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeCaller{res: answer(t, struct{}{})}
			if err := call(NewLifecycle(f)); err != nil {
				t.Fatal(err)
			}
			if f.ctxErr != nil {
				t.Errorf("the call's context was done (%v); the caller's cancel reached it", f.ctxErr)
			}
			if !f.hasDeadline {
				t.Fatal("the call has no deadline")
			}
			if left := time.Until(f.deadline); left > ReturnTimeout || left < ReturnTimeout-time.Minute {
				t.Errorf("the call's deadline is %v away, want about %v", left, ReturnTimeout)
			}
		})
	}
}

func TestLifecycleSweep(t *testing.T) {
	swept := []agentworkspace.Swept{{ID: "place-0"}}
	f := &fakeCaller{res: answer(t, swept)}
	got, err := NewLifecycle(f).Sweep(context.Background())
	expectInline(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if f.call.Tool != "sweep" {
		t.Errorf("tool = %q, want sweep", f.call.Tool)
	}
	if len(got) != 1 || got[0].ID != "place-0" {
		t.Errorf("Sweep = %+v, want the place-0 swept", got)
	}
}

// The places set's calls send the ids they are given, and read the maker's
// answers.
func TestLifecyclePlacesCalls(t *testing.T) {
	made := map[string]any{"made": agentworkspace.Made{ID: "0123456789ab"}}
	brought := agentworkspace.Brought{Repos: []agentworkspace.BroughtRepo{{Path: "."}}}
	ctx := context.Background()
	for _, tc := range []struct {
		tool, args string
		res        any
		call       func(*Lifecycle) (any, error)
		want       any
	}{
		{"derive", `{"from":"ffffffffffff"}`, made,
			func(l *Lifecycle) (any, error) { m, err := l.Derive(ctx, "ffffffffffff", nil); return m.ID, err }, "0123456789ab"},
		{"bring", `{"from":"0123456789ab","as":"x"}`, brought,
			func(l *Lifecycle) (any, error) { return l.Bring(ctx, "0123456789ab", "x") }, brought},
		{"drop", `{"place":"0123456789ab"}`, map[string]any{},
			func(l *Lifecycle) (any, error) { return nil, l.Drop(ctx, "0123456789ab") }, nil},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			f := &fakeCaller{res: answer(t, tc.res)}
			got, err := tc.call(NewLifecycle(f))
			expectInline(t, f)
			if err != nil {
				t.Fatal(err)
			}
			if f.call.Tool != tc.tool || string(f.call.Args) != tc.args {
				t.Errorf("sent %s %s, want %s %s", f.call.Tool, f.call.Args, tc.tool, tc.args)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("answer %+v, want %+v", got, tc.want)
			}
		})
	}
}

// checkErr fails the test unless err is nil when want is "", and otherwise an
// error whose text contains want.
func checkErr(t *testing.T, err error, want string) {
	t.Helper()
	switch {
	case want == "" && err != nil:
		t.Fatalf("unexpected error: %v", err)
	case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
		t.Fatalf("error = %v, want one containing %q", err, want)
	}
}

// A group's two arguments go with a make and a derive that name one, and with no other.
func TestLifecycleNamesAGroup(t *testing.T) {
	group := &agentworkspace.PlaceGroup{Name: "site", Member: "web"}
	for _, tc := range []struct {
		name  string
		call  func(*Lifecycle) error
		wants string
	}{
		{"make", func(l *Lifecycle) error {
			_, _, err := l.Make(t.Context(), agentworkspace.ModeClone, false, group)
			return err
		}, `{"mode":"clone","group":"site","member":"web"}`},
		{"derive", func(l *Lifecycle) error { _, err := l.Derive(t.Context(), "p1", group); return err }, `{"from":"p1","group":"site","member":"web"}`},
		{"derive", func(l *Lifecycle) error { _, err := l.Derive(t.Context(), "p1", nil); return err }, `{"from":"p1"}`},
	} {
		f := &fakeCaller{res: agenttool.Text(`{"made":{"id":"p2"}}`)}
		if err := tc.call(NewLifecycle(f)); err != nil {
			t.Fatal(err)
		}
		if f.call.Tool != tc.name || string(f.call.Args) != tc.wants {
			t.Errorf("%s %s, want %s %s", f.call.Tool, f.call.Args, tc.name, tc.wants)
		}
	}
}
