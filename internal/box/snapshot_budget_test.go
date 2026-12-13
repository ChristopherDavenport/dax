package box

// This file tests the inline budget of ManifestDiffs: the Text of one fetch's
// differences stays within diffInlineBudget, a difference past it is written
// whole to its Full file, and the question that shows them stays well under
// the answer line's limit.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// budgetDiffs makes n manifests, each a go.mod of lines lines (about 100 bytes
// each) that HEAD does not hold, and returns ManifestDiffs' differences of
// them, with the whole of each written to a new output directory. Every
// manifest's difference has the same size, so the budget runs out at the same
// point for each of them.
func budgetDiffs(t *testing.T, n, lines int) []ManifestDiff {
	t.Helper()
	repo := hostRepo(t)
	scratch := t.TempDir()
	var body strings.Builder
	for i := 1; i <= lines; i++ {
		fmt.Fprintf(&body, "line %03d %s\n", i, strings.Repeat("x", 90))
	}
	files := map[string]string{}
	snap := Snap{Files: map[string]string{}}
	for i := range n {
		p := fmt.Sprintf("m%03d/go.mod", i)
		files[p] = body.String()
		snap.Files[p] = ""
	}
	writeFiles(t, scratch, files)
	diffs, err := ManifestDiffs(context.Background(), repo, snap, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return diffs
}

// TestManifestDiffsBudget: the Text of all the differences together stays
// within diffInlineBudget. The differences before the budget runs out keep
// their text; those after it have no text, are Truncated, and their Full file
// holds the whole difference.
func TestManifestDiffsBudget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   int
		lines   int
		wantCut bool // whether some difference has no Text
	}{
		{name: "differences within the budget keep their text", files: 5, lines: 3},
		{name: "differences past the budget have no text", files: 60, lines: 100, wantCut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diffs := budgetDiffs(t, tc.files, tc.lines)
			if len(diffs) != tc.files {
				t.Fatalf("ManifestDiffs = %d diffs, want %d", len(diffs), tc.files)
			}
			total, noText, firstNoText := 0, 0, -1
			for i, d := range diffs {
				total += len(d.Text)
				if d.Text == "" {
					noText++
					if firstNoText < 0 {
						firstNoText = i
					}
					if !d.Truncated || d.Full == "" {
						t.Errorf("%s: no Text but Truncated %v, Full %q; want Truncated with a Full file", d.Path, d.Truncated, d.Full)
						continue
					}
				} else if firstNoText >= 0 {
					t.Errorf("%s keeps its Text after %s lost its", d.Path, diffs[firstNoText].Path)
				}
				if !d.Truncated {
					continue
				}
				b, err := os.ReadFile(d.Full)
				if err != nil {
					t.Fatal(err)
				}
				if got := countLines(b); got != d.Lines || len(b) != d.Bytes {
					t.Errorf("%s: its Full file is %d lines and %d bytes, want %d and %d", d.Path, got, len(b), d.Lines, d.Bytes)
				}
				if !strings.Contains(string(b), "+line 001 ") || !strings.Contains(string(b), "+line 100 ") {
					t.Errorf("%s: its Full file lacks lines of the whole difference", d.Path)
				}
			}
			if total > diffInlineBudget {
				t.Errorf("the Text of all the differences is %d bytes, want at most %d", total, diffInlineBudget)
			}
			if (noText > 0) != tc.wantCut {
				t.Errorf("%d differences have no Text, want some: %t", noText, tc.wantCut)
			}
		})
	}
}

// TestFetchQuestionBudgetedDiffs: the question for many differences past the
// budget stays under 300 KiB, and shows every manifest's header line.
func TestFetchQuestionBudgetedDiffs(t *testing.T) {
	diffs := budgetDiffs(t, 60, 100)
	p := FetchPrepared{
		Ecosystem: "go",
		Repo:      "/r",
		Dir:       ".",
		Hosts:     []string{"proxy.golang.org"},
		Commands:  [][]string{{"go", "mod", "download"}},
		Diffs:     diffs,
	}
	q := fetchQuestion(p)
	if n := len(q); n >= 300<<10 {
		t.Errorf("the question is %d bytes, want under 300 KiB", n)
	}
	if got := strings.Count(q, "\n--- m"); got != len(diffs) {
		t.Errorf("the question shows %d manifest headers, want %d", got, len(diffs))
	}
	if strings.Contains(q, "\n\n") {
		t.Errorf("the question has an empty line:\n%.300s", q)
	}
}

// TestFetchQuestionCutWithoutText: a cut difference with no Text shows its
// header line and the note, and no empty body; one with Text shows its body.
func TestFetchQuestionCutWithoutText(t *testing.T) {
	for _, tc := range []struct {
		name string
		diff ManifestDiff
		want string
	}{
		{
			name: "a cut difference with no Text",
			diff: ManifestDiff{Path: "go.sum", Lines: 300, Bytes: 9000, Truncated: true, Full: "/tmp/go.sum.diff"},
			want: "--- go.sum (cut; whole difference in /tmp/go.sum.diff)\nAnything the box wrote",
		},
		{
			name: "a cut difference with Text",
			diff: ManifestDiff{Path: "go.sum", Text: "+x\n", Lines: 300, Bytes: 9000, Truncated: true, Full: "/tmp/go.sum.diff"},
			want: "--- go.sum (cut; whole difference in /tmp/go.sum.diff)\n+x\nAnything the box wrote",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := FetchPrepared{Ecosystem: "go", Repo: "/r", Dir: ".", Hosts: []string{"proxy.golang.org"}, Commands: [][]string{{"go", "mod", "download"}}, Diffs: []ManifestDiff{tc.diff}}
			got := fetchQuestion(p)
			if !strings.Contains(got, tc.want) {
				t.Errorf("fetchQuestion lacks %q:\n%s", tc.want, got)
			}
			if strings.Contains(got, "\n\n") {
				t.Errorf("fetchQuestion has an empty line:\n%s", got)
			}
		})
	}
}

// budgetNote is the rest of the line that counts the differences cut or not
// shown inline, after its numbers.
const budgetNote = " differences are cut or not shown inline; their whole differences are in the files named below.\n"

// TestFetchQuestionBudgetLine: the differences section says, before its first
// difference, how many of its differences are cut or not shown inline, out of
// the differences that changed; it says nothing when every difference is whole.
func TestFetchQuestionBudgetLine(t *testing.T) {
	cut := func(path string, lines int) ManifestDiff {
		return ManifestDiff{Path: path, Lines: lines, Bytes: 9000, Truncated: true, Full: "/tmp/" + path + ".diff"}
	}
	for _, tc := range []struct {
		name  string
		diffs []ManifestDiff
		want  string // the count line, "" for none
	}{
		{
			name:  "every difference whole",
			diffs: []ManifestDiff{{Path: "go.mod", Text: "+x\n", Lines: 1}, {Path: "go.sum"}},
		},
		{
			name:  "a difference past the budget has no text",
			diffs: []ManifestDiff{{Path: "go.mod", Text: "+x\n", Lines: 1}, cut("go.sum", 300)},
			want:  "1 of 2" + budgetNote,
		},
		{
			name:  "a difference cut to its own size keeps its text",
			diffs: []ManifestDiff{{Path: "go.sum", Text: "+x\n", Lines: 300, Bytes: 9000, Truncated: true, Full: "/tmp/go.sum.diff"}},
			want:  "1 of 1" + budgetNote,
		},
		{
			name:  "an unchanged manifest is not a difference",
			diffs: []ManifestDiff{{Path: "a.mod"}, cut("b.mod", 300), {Path: "c.mod"}, {Path: "d.mod", Text: "+x\n", Lines: 1}},
			want:  "1 of 2" + budgetNote,
		},
		{
			name: "cut and whole differences together",
			diffs: []ManifestDiff{
				{Path: "a.mod", Text: "+a\n", Lines: 3},
				cut("b.mod", 300),
				{Path: "c.mod"},
				cut("d.mod", 200),
				{Path: "e.mod", Text: "+e\n", Lines: 4},
			},
			want: "2 of 4" + budgetNote,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := fetchQuestion(FetchPrepared{Ecosystem: "go", Repo: "/r", Dir: ".", Hosts: []string{"proxy.golang.org"}, Commands: [][]string{{"go", "mod", "download"}}, Diffs: tc.diffs})
			if tc.want == "" {
				if strings.Contains(q, "not shown inline") {
					t.Errorf("the question counts cut differences it does not have:\n%s", q)
				}
				return
			}
			if !strings.Contains(q, "Changes from HEAD the fetch sends:\n"+tc.want) {
				t.Errorf("the question lacks the count line %q before its first difference:\n%s", tc.want, q)
			}
		})
	}
}

// TestFetchQuestionBudgetLineOfABudget: a fetch whose differences all pass the
// inline budget says so with their number, and a fetch of small ones says nothing.
func TestFetchQuestionBudgetLineOfABudget(t *testing.T) {
	for _, tc := range []struct {
		name         string
		files, lines int
		want         string
	}{
		{name: "every difference past the budget", files: 60, lines: 100, want: "60 of 60" + budgetNote},
		{name: "every difference within the budget", files: 5, lines: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diffs := budgetDiffs(t, tc.files, tc.lines)
			q := fetchQuestion(FetchPrepared{Ecosystem: "go", Repo: "/r", Dir: ".", Hosts: []string{"proxy.golang.org"}, Commands: [][]string{{"go", "mod", "download"}}, Diffs: diffs})
			if tc.want == "" {
				if strings.Contains(q, "not shown inline") {
					t.Errorf("the question counts cut differences it does not have:\n%.300s", q)
				}
				return
			}
			if !strings.Contains(q, "Changes from HEAD the fetch sends:\n"+tc.want) {
				t.Errorf("the question lacks the count line %q:\n%.300s", tc.want, q)
			}
		})
	}
}

// TestFetchPreparedDiffsNotSent: the answer to dax carries the question, not
// the differences a second time, so a prepared fetch's JSON has no diffs key.
func TestFetchPreparedDiffsNotSent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		diffs []ManifestDiff
	}{
		{name: "no differences"},
		{name: "a difference with Text", diffs: []ManifestDiff{{Path: "go.mod", Text: "+x\n", Lines: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(FetchPrepared{ID: "0123456789abcdef", Diffs: tc.diffs, Text: "q"})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "diffs") || strings.Contains(string(b), "go.mod") {
				t.Errorf("the JSON sends the differences: %s", b)
			}
		})
	}
}
