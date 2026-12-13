package box

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestRunFetchPlanRunsInOrderInDir checks that the commands run in order, in
// the plan's directory, so the second sees the first's file, and that stdout
// and stderr reach the writers.
func TestRunFetchPlanRunsInOrderInDir(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	p := FetchPlan{
		Dir: dir,
		Commands: [][]string{
			{"sh", "-c", "echo one > first.txt"},
			{"sh", "-c", "cat first.txt"},
			{"sh", "-c", "echo oops >&2"},
		},
	}
	res, err := RunFetchPlan(context.Background(), p, &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	if want := (FetchRunResult{Ran: 3}); res != want {
		t.Errorf("result = %+v, want %+v", res, want)
	}
	if out.String() != "one\n" {
		t.Errorf("stdout = %q, want the second command's output", out.String())
	}
	if errOut.String() != "oops\n" {
		t.Errorf("stderr = %q, want %q", errOut.String(), "oops\n")
	}
}

// TestRunFetchPlanEnvironment checks the environment a command gets: PATH and
// HOME from this process, the plan's entries after them with a later entry
// winning, and nothing else inherited.
func TestRunFetchPlanEnvironment(t *testing.T) {
	t.Setenv("HOME", "/fetch-home")
	t.Setenv("DAX_FETCH_INHERIT", "leaked")
	t.Setenv("HTTPS_PROXY", "http://172.31.0.2:3128")
	cases := []struct {
		name string
		env  []string
		cmd  string
		want string
	}{
		{"home from the process", nil, `echo $HOME`, "/fetch-home"},
		{"an inherited variable is not seen", nil, `echo ${DAX_FETCH_INHERIT:-unset}`, "unset"},
		{"the plan's variable reaches the command", []string{"X=one"}, `echo $X`, "one"},
		{"a later entry overrides an earlier one", []string{"X=first", "X=second"}, `echo $X`, "second"},
		{"the plan's HOME overrides the process's", []string{"HOME=/elsewhere"}, `echo $HOME`, "/elsewhere"},
		{"PATH is set", nil, `echo ${PATH:+set}`, "set"},
		{"the sidecar's proxy reaches the command", nil, `echo $HTTPS_PROXY`, "http://172.31.0.2:3128"},
		{"a proxy variable the process lacks stays unset", nil, `echo ${http_proxy:-unset}`, "unset"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			p := FetchPlan{Dir: t.TempDir(), Env: tc.env, Commands: [][]string{{"sh", "-c", tc.cmd}}}
			res, err := RunFetchPlan(context.Background(), p, &out, &out)
			if err != nil {
				t.Fatal(err)
			}
			if res.Ran != 1 || res.Failed != "" {
				t.Fatalf("result = %+v, want the command to run", res)
			}
			if got := out.String(); got != tc.want+"\n" {
				t.Errorf("the command printed %q, want %q", got, tc.want+"\n")
			}
		})
	}
}

// TestRunFetchPlanStopsAtTheFirstFailure checks that a command exiting non-zero
// is a result that stops the plan: the command after it never runs.
func TestRunFetchPlanStopsAtTheFirstFailure(t *testing.T) {
	dir := t.TempDir()
	p := FetchPlan{
		Dir: dir,
		Commands: [][]string{
			{"sh", "-c", "touch first"},
			{"sh", "-c", "exit 3"},
			{"sh", "-c", "touch third"},
		},
	}
	res, err := RunFetchPlan(context.Background(), p, &bytes.Buffer{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("a failed command is a result, not an error: %v", err)
	}
	want := FetchRunResult{Ran: 1, Failed: "sh -c exit 3", Exit: 3}
	if res != want {
		t.Errorf("result = %+v, want %+v", res, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "first")); err != nil {
		t.Errorf("the command before the failure did not run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "third")); !os.IsNotExist(err) {
		t.Errorf("the command after the failure ran: %v", err)
	}
}

// TestRunFetchPlanMissingProgram checks that a command that cannot start is a
// failure with exit status 127, not an error.
func TestRunFetchPlanMissingProgram(t *testing.T) {
	p := FetchPlan{
		Dir:      t.TempDir(),
		Commands: [][]string{{"dax-fetch-no-such-program-xyz", "arg"}},
	}
	res, err := RunFetchPlan(context.Background(), p, &bytes.Buffer{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("a command that cannot start is a result, not an error: %v", err)
	}
	want := FetchRunResult{Ran: 0, Failed: "dax-fetch-no-such-program-xyz arg", Exit: 127}
	if res != want {
		t.Errorf("result = %+v, want %+v", res, want)
	}
}

// TestRunFetchPlanRefusesAPlanThatCannotRun checks the plans that are errors:
// no commands, an empty command, and a directory that is not an existing
// absolute one.
func TestRunFetchPlanRefusesAPlanThatCannotRun(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name     string
		dir      string
		commands [][]string
	}{
		{"no commands", dir, nil},
		{"an empty command", dir, [][]string{{"sh", "-c", "true"}, {}}},
		{"a relative dir", "relative/dir", [][]string{{"sh", "-c", "true"}}},
		{"an empty dir", "", [][]string{{"sh", "-c", "true"}}},
		{"a dir that does not exist", filepath.Join(dir, "missing"), [][]string{{"sh", "-c", "true"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := FetchPlan{Dir: tc.dir, Commands: tc.commands}
			res, err := RunFetchPlan(context.Background(), p, &bytes.Buffer{}, &bytes.Buffer{})
			if err == nil {
				t.Errorf("no error, result %+v; want an error", res)
			}
			if !reflect.DeepEqual(res, FetchRunResult{}) {
				t.Errorf("result = %+v, want none when the plan cannot run", res)
			}
		})
	}
}
