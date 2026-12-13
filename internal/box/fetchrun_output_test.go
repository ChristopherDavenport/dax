package box

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFetchTail checks that the tail keeps the last limit bytes written, over
// writes of any size, and never holds more than three times the limit.
func TestFetchTail(t *testing.T) {
	cases := []struct {
		name   string
		writes []string
		limit  int
		want   string
	}{
		{name: "nothing written", limit: 4, want: ""},
		{name: "fewer bytes than the limit", writes: []string{"ab", "cd"}, limit: 4, want: "abcd"},
		{name: "exactly the limit", writes: []string{"ab", "cd"}, limit: 4, want: "abcd"},
		{name: "many small writes", writes: []string{"ab", "cd", "ef", "gh", "ij"}, limit: 4, want: "ghij"},
		{name: "one write larger than the limit", writes: []string{"0123456789"}, limit: 4, want: "6789"},
		{name: "a large write after small ones", writes: []string{"ab", "0123456789"}, limit: 4, want: "6789"},
		{name: "many writes past the buffer's trim", writes: append(repeatString("a", 100), "z"), limit: 4, want: "aaaz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tail := &fetchTail{limit: tc.limit}
			for _, w := range tc.writes {
				if n, err := tail.Write([]byte(w)); err != nil || n != len(w) {
					t.Fatalf("Write(%q) = %d, %v", w, n, err)
				}
				if len(tail.buf) > 3*tc.limit {
					t.Fatalf("the buffer holds %d bytes, more than three times the limit %d", len(tail.buf), tc.limit)
				}
			}
			if got := string(tail.Bytes()); got != tc.want {
				t.Errorf("Bytes() = %q, want %q", got, tc.want)
			}
		})
	}
}

// repeatString is s, n times over, as a list of writes.
func repeatString(s string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}
	return out
}

// TestRunFetchPlanWithOutput checks that the commands' output reaches the file
// as its last fetchOutputLimit bytes when a command fails, that a link left
// where the file goes is replaced and not followed, and that a plan that
// cannot run leaves an empty file.
func TestRunFetchPlanWithOutput(t *testing.T) {
	t.Run("a failing command's output keeps its last bytes", func(t *testing.T) {
		output := filepath.Join(t.TempDir(), "output.txt")
		p := FetchPlan{
			Dir: t.TempDir(),
			Commands: [][]string{
				{"sh", "-c", "i=0; while [ $i -lt 10000 ]; do echo line$i; i=$((i+1)); done; exit 3"},
			},
		}
		res, err := RunFetchPlanWithOutput(context.Background(), p, output)
		if err != nil {
			t.Fatal(err)
		}
		if res.Failed == "" || res.Exit != 3 {
			t.Errorf("result = %+v, want the command to fail with 3", res)
		}
		data, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != fetchOutputLimit || !strings.HasSuffix(string(data), "line9999\n") {
			t.Errorf("the output is %d bytes ending %q; want the last %d bytes, ending at line9999", len(data), data[max(0, len(data)-12):], fetchOutputLimit)
		}
	})
	t.Run("a link where the file goes is replaced, not followed", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		if err := os.WriteFile(target, []byte("untouched"), 0o600); err != nil {
			t.Fatal(err)
		}
		output := filepath.Join(dir, "output.txt")
		if err := os.Symlink(target, output); err != nil {
			t.Fatal(err)
		}
		p := FetchPlan{Dir: dir, Commands: [][]string{{"sh", "-c", "echo fresh"}}}
		if _, err := RunFetchPlanWithOutput(context.Background(), p, output); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(target); string(got) != "untouched" {
			t.Errorf("the link's target was written: %q", got)
		}
		if got, _ := os.ReadFile(output); string(got) != "fresh\n" {
			t.Errorf("the output = %q, want %q", got, "fresh\n")
		}
	})
	t.Run("a plan that cannot run leaves an empty file", func(t *testing.T) {
		output := filepath.Join(t.TempDir(), "output.txt")
		if _, err := RunFetchPlanWithOutput(context.Background(), FetchPlan{Dir: t.TempDir()}, output); err == nil {
			t.Fatal("no error for a plan with no commands")
		}
		if data, err := os.ReadFile(output); err != nil || len(data) != 0 {
			t.Errorf("the output = %q, %v; want an empty file", data, err)
		}
	})
}
