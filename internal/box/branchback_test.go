package box

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// backBox is the box's name and its eight hex id, which the branches
// dax/<id>/<name> carry.
const backBox = "1a2b3c4d"

// backFixture is a repository with main at one commit, and the clone for
// backBox made of it, as the box sees it: the clone at Path, its
// alternates pointing at the host's objects so git runs here. out is the
// directory branch-back writes into.
type backFixture struct {
	repo, clone, out, start string
	status                  []string // the host's worktree status, as the clone was made
	m                       Manifest
}

// newBackFixture makes a backFixture. host, when set, changes the
// repository before the clone is made, so the clone carries it.
func newBackFixture(t *testing.T, host func(t *testing.T, repo string)) backFixture {
	t.Helper()
	return newBackFixtureFrom(t, host, "")
}

// newBackFixtureFrom is newBackFixture with the clone started from the branch
// from ("" for the repository's HEAD).
func newBackFixtureFrom(t *testing.T, host func(t *testing.T, repo string), from string) backFixture {
	t.Helper()
	gitEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "app")
	gitRun(t, root, "init", "--quiet", "-b", "main", repo)
	commit(t, repo, "a.txt", "one")
	if host != nil {
		host(t, repo)
	}
	start := gitRun(t, repo, "rev-parse", "main")
	status := statusLines(t, repo)
	rc, err := MakeClone(context.Background(), backBox, repo, filepath.Join(root, "clone"), &ObjectSlots{}, from)
	if err != nil {
		t.Fatal(err)
	}
	hostAlternates(t, rc)
	rc.Path = rc.Clone // in the box, the clone is at its repository's path
	out := filepath.Join(root, "out")
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	return backFixture{
		repo:   repo,
		clone:  rc.Clone,
		out:    out,
		start:  start,
		status: status,
		m:      Manifest{Box: backBox, Repos: []RepoClone{rc}},
	}
}

// branchBackOnce runs BranchBack for fx and checks it gave one result.
func branchBackOnce(t *testing.T, fx backFixture) BackResult {
	t.Helper()
	res, err := BranchBack(context.Background(), backBox, fx.m, fx.out)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 {
		t.Fatalf("BranchBack gave %d results, want one per repository", len(res))
	}
	return res[0]
}

// backBranches is the host's branches under dax/, by name, with the commit
// each names.
func backBranches(t *testing.T, repo string) map[string]string {
	t.Helper()
	got := map[string]string{}
	listed := gitRun(t, repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/dax/")
	for _, line := range strings.Split(listed, "\n") {
		if name, oid, ok := strings.Cut(line, " "); ok {
			got[strings.TrimPrefix(name, "refs/heads/")] = oid
		}
	}
	return got
}

// linesOf is each branch in brought as the session is told it, "<branch> (<n>
// commits)".
func linesOf(brought []Brought) []string {
	var lines []string
	for _, b := range brought {
		lines = append(lines, b.line())
	}
	return lines
}

// checkHostUntouched checks that the host repository is as it was: main
// checked out at its start, its worktree as the clone was made (a change
// the clone carried is still there), and no temporary ref left behind by
// a fetch.
func checkHostUntouched(t *testing.T, fx backFixture) {
	t.Helper()
	repo := fx.repo
	if got := gitRun(t, repo, "symbolic-ref", "HEAD"); got != "refs/heads/main" {
		t.Errorf("HEAD = %q, want refs/heads/main", got)
	}
	if got := gitRun(t, repo, "rev-parse", "main"); got != fx.start {
		t.Errorf("main = %s, want its start %s", got, fx.start)
	}
	if got := statusLines(t, repo); !reflect.DeepEqual(got, fx.status) {
		t.Errorf("host worktree status = %q, want %q", got, fx.status)
	}
	if got := gitRun(t, repo, "for-each-ref", "--format=%(refname)", "refs/dax-box/"); got != "" {
		t.Errorf("temporary refs left: %q", got)
	}
}

// checkResultFile reads out/result.json back and checks it holds res.
func checkResultFile(t *testing.T, out string, res []BackResult) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got []BackResult
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("result.json: %v", err)
	}
	if !reflect.DeepEqual(got, res) {
		t.Errorf("result.json = %+v, want %+v", got, res)
	}
}

// divergedAt makes a commit that main does not reach, and names it ref.
func divergedAt(t *testing.T, repo, ref string) {
	t.Helper()
	tree := gitRun(t, repo, "rev-parse", "HEAD^{tree}")
	oid := gitRun(t, repo, "commit-tree", tree, "-m", "not main's history")
	gitRun(t, repo, "update-ref", ref, oid)
}

func TestBranchBack(t *testing.T) {
	cases := []struct {
		name      string
		host      func(t *testing.T, repo string)  // the repository, before the clone is made
		work      func(t *testing.T, clone string) // the box's work in the clone
		committed bool                             // whether a worktree was committed
		refs      []string                         // each brought-back ref, as name:commits
		lines     []string                         // what FetchBack names them
	}{
		{
			name: "an untouched clone brings nothing back",
		},
		{
			name:      "an uncommitted edit is committed and main comes back",
			work:      func(t *testing.T, clone string) { writeFile(t, clone, "a.txt", "two") },
			committed: true,
			refs:      []string{"main:1"},
			lines:     []string{"dax/1a2b3c4d/main (1 commit)"},
		},
		{
			name: "a change the clone carried and the agent left alone",
			host: func(t *testing.T, repo string) { writeFile(t, repo, "a.txt", "dirty") },
		},
		{
			name: "a carried change the agent undid",
			host: func(t *testing.T, repo string) { writeFile(t, repo, "a.txt", "dirty") },
			work: func(t *testing.T, clone string) { gitRun(t, clone, "checkout", "--", "a.txt") },
		},
		{
			name: "main moved and a new feature branch has commits of its own",
			work: func(t *testing.T, clone string) {
				commit(t, clone, "b.txt", "b")
				gitRun(t, clone, "checkout", "--quiet", "-b", "feature")
				commit(t, clone, "c.txt", "c")
				gitRun(t, clone, "checkout", "--quiet", "main")
			},
			refs:  []string{"feature:2", "main:1"},
			lines: []string{"dax/1a2b3c4d/feature (2 commits)", "dax/1a2b3c4d/main (1 commit)"},
		},
		{
			name: "a new branch at an existing commit brings nothing back",
			work: func(t *testing.T, clone string) { gitRun(t, clone, "branch", "twin") },
		},
		{
			name: "a detached HEAD that moved comes back as detached",
			work: func(t *testing.T, clone string) {
				gitRun(t, clone, "checkout", "--quiet", "--detach")
				commit(t, clone, "a.txt", "two")
			},
			refs:  []string{"detached:1"},
			lines: []string{"dax/1a2b3c4d/detached (1 commit)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newBackFixture(t, tc.host)
			if tc.work != nil {
				tc.work(t, fx.clone)
			}
			res, err := BranchBack(context.Background(), backBox, fx.m, fx.out)
			if err != nil {
				t.Fatal(err)
			}
			if len(res) != 1 {
				t.Fatalf("BranchBack gave %d results, want one per repository", len(res))
			}
			r := res[0]
			if got := len(r.Committed) > 0; got != tc.committed {
				t.Errorf("committed = %q, want committed %v", r.Committed, tc.committed)
			}
			var refs []string
			for _, ref := range r.Refs {
				refs = append(refs, fmt.Sprintf("%s:%d", ref.Name, ref.Commits))
			}
			if !reflect.DeepEqual(refs, tc.refs) {
				t.Errorf("refs = %q, want %q", refs, tc.refs)
			}
			if (r.Bundle != "") != (len(tc.refs) > 0) {
				t.Errorf("bundle = %q for %d refs", r.Bundle, len(tc.refs))
			}
			checkResultFile(t, fx.out, res)

			var lines []string
			if len(tc.refs) > 0 {
				var brought []Brought
				brought, err = FetchBack(context.Background(), fx.repo, backBox, filepath.Join(fx.out, r.Bundle), r.Refs)
				if err != nil {
					t.Fatal(err)
				}
				lines = linesOf(brought)
			}
			if !reflect.DeepEqual(lines, tc.lines) {
				t.Errorf("FetchBack named %q, want %q", lines, tc.lines)
			}
			checkHostUntouched(t, fx)
		})
	}
}

func TestBranchBackCommitsTheLeftoverWork(t *testing.T) {
	fx := newBackFixture(t, nil)
	writeFile(t, fx.clone, "a.txt", "two")
	// The clone has no identity, so the commit takes dax's from -c.
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "") // restored when the test ends
		os.Unsetenv(k)
	}
	r := branchBackOnce(t, fx)
	if !reflect.DeepEqual(r.Committed, []string{fx.clone}) {
		t.Fatalf("Committed = %q, want the clone", r.Committed)
	}
	if got := gitRun(t, fx.clone, "rev-parse", "main"); got == fx.start {
		t.Error("the clone's main did not move")
	}
	brought, err := FetchBack(context.Background(), fx.repo, backBox, filepath.Join(fx.out, r.Bundle), r.Refs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dax/1a2b3c4d/main (1 commit)"}; !reflect.DeepEqual(linesOf(brought), want) {
		t.Fatalf("FetchBack named %q, want %q", linesOf(brought), want)
	}
	branch := "dax/" + backBox + "/main"
	if got := gitRun(t, fx.repo, "log", "-1", "--format=%s", branch); got != "dax: work left uncommitted in box "+backBox {
		t.Errorf("commit message = %q", got)
	}
	if got := gitRun(t, fx.repo, "log", "-1", "--format=%an <%ae>", branch); got != "dax <noreply@dax.invalid>" {
		t.Errorf("commit author = %q, want dax's identity", got)
	}
	if got := gitRun(t, fx.repo, "rev-parse", branch+"^"); got != fx.start {
		t.Errorf("the commit's parent = %s, want the start %s", got, fx.start)
	}
	checkHostUntouched(t, fx)
}

func TestBranchBackCommitsAnAddedWorktree(t *testing.T) {
	fx := newBackFixture(t, nil)
	wt := filepath.Join(filepath.Dir(fx.clone), "wt")
	gitRun(t, fx.clone, "worktree", "add", "--quiet", "-b", "wt-feat", wt)
	writeFile(t, wt, "b.txt", "new")
	r := branchBackOnce(t, fx)
	if !reflect.DeepEqual(r.Committed, []string{wt}) {
		t.Fatalf("Committed = %q, want the added worktree %q", r.Committed, wt)
	}
	brought, err := FetchBack(context.Background(), fx.repo, backBox, filepath.Join(fx.out, r.Bundle), r.Refs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dax/1a2b3c4d/wt-feat (1 commit)"}; !reflect.DeepEqual(linesOf(brought), want) {
		t.Errorf("FetchBack named %q, want %q", linesOf(brought), want)
	}
	checkHostUntouched(t, fx)
}

func TestFetchBackNamesTheBranch(t *testing.T) {
	cases := []struct {
		name string
		pre  func(t *testing.T, repo, start string) // the host's branches before the fetch
		want string                                 // the branch the work lands on, after dax/<id>/
	}{
		{
			name: "a new branch takes the name",
			want: "main",
		},
		{
			name: "an existing branch the work fast-forwards is moved",
			pre: func(t *testing.T, repo, start string) {
				gitRun(t, repo, "update-ref", "refs/heads/dax/"+backBox+"/main", start)
			},
			want: "main",
		},
		{
			name: "an existing branch the work does not fast-forward gets -2",
			pre: func(t *testing.T, repo, _ string) {
				divergedAt(t, repo, "refs/heads/dax/"+backBox+"/main")
			},
			want: "main-2",
		},
		{
			name: "an existing branch checked out in a worktree gets -2",
			pre: func(t *testing.T, repo, start string) {
				gitRun(t, repo, "update-ref", "refs/heads/dax/"+backBox+"/main", start)
				gitRun(t, repo, "worktree", "add", "--quiet", filepath.Join(t.TempDir(), "wt"), "dax/"+backBox+"/main")
			},
			want: "main-2",
		},
		{
			name: "the names -2 and up that are taken are passed over",
			pre: func(t *testing.T, repo, _ string) {
				divergedAt(t, repo, "refs/heads/dax/"+backBox+"/main")
				divergedAt(t, repo, "refs/heads/dax/"+backBox+"/main-2")
			},
			want: "main-3",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newBackFixture(t, nil)
			writeFile(t, fx.clone, "a.txt", "two")
			r := branchBackOnce(t, fx)
			if tc.pre != nil {
				tc.pre(t, fx.repo, fx.start)
			}
			before := backBranches(t, fx.repo)
			brought, err := FetchBack(context.Background(), fx.repo, backBox, filepath.Join(fx.out, r.Bundle), r.Refs)
			if err != nil {
				t.Fatal(err)
			}
			want := "dax/" + backBox + "/" + tc.want
			if wantBrought := []Brought{{Repo: fx.repo, Branch: want, Commits: 1}}; !reflect.DeepEqual(brought, wantBrought) {
				t.Errorf("FetchBack gave %+v, want %+v", brought, wantBrought)
			}
			after := backBranches(t, fx.repo)
			if after[want] != r.Refs[0].OID {
				t.Errorf("%s = %s, want the work's %s", want, after[want], r.Refs[0].OID)
			}
			for name, oid := range before {
				if name != want && after[name] != oid {
					t.Errorf("%s moved from %s to %s", name, oid, after[name])
				}
			}
			checkHostUntouched(t, fx)
		})
	}
}

// TestBranchBackResumesABoxBranch is the clone a resumed session starts from a
// box's branch: the work fast-forwards that branch in the repository, and when
// the host moved it meanwhile, the work takes its -2 name. Either way no branch
// is made under the new box's id.
func TestBranchBackResumesABoxBranch(t *testing.T) {
	const oldBox = "9f8e7d6c"
	const from = "dax/" + oldBox + "/main"
	cases := []struct {
		name  string
		moved bool   // the host moves the branch before the work is fetched back
		want  string // the branch the work lands on
	}{
		{name: "the work fast-forwards the branch it started from", want: from},
		{name: "the host moved the branch meanwhile", moved: true, want: from + "-2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newBackFixtureFrom(t, func(t *testing.T, repo string) {
				gitRun(t, repo, "branch", from)
			}, from)
			commit(t, fx.clone, "b.txt", "b")
			r := branchBackOnce(t, fx)
			if len(r.Refs) != 1 || r.Refs[0].Name != from {
				t.Fatalf("BranchBack brought back %+v, want only %s", r.Refs, from)
			}
			if tc.moved {
				divergedAt(t, fx.repo, "refs/heads/"+from)
			}
			brought, err := FetchBack(context.Background(), fx.repo, backBox, filepath.Join(fx.out, r.Bundle), r.Refs)
			if err != nil {
				t.Fatal(err)
			}
			if want := []Brought{{Repo: fx.repo, Branch: tc.want, Commits: 1}}; !reflect.DeepEqual(brought, want) {
				t.Errorf("FetchBack gave %+v, want %+v", brought, want)
			}
			after := backBranches(t, fx.repo)
			if after[tc.want] != r.Refs[0].OID {
				t.Errorf("%s = %s, want the work's %s", tc.want, after[tc.want], r.Refs[0].OID)
			}
			for name := range after {
				if strings.HasPrefix(name, "dax/"+backBox+"/") {
					t.Errorf("a branch %s is made under the new box's id", name)
				}
			}
			checkHostUntouched(t, fx)
		})
	}
}

func TestFetchBackRefusesACorruptBundle(t *testing.T) {
	cases := []struct {
		name string
		size func(n int64) int64 // the length the bundle is cut to
	}{
		{name: "cut in half", size: func(n int64) int64 { return n / 2 }},
		{name: "cut in its header", size: func(int64) int64 { return 20 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newBackFixture(t, nil)
			writeFile(t, fx.clone, "a.txt", "two")
			r := branchBackOnce(t, fx)
			file := filepath.Join(fx.out, r.Bundle)
			fi, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(file, tc.size(fi.Size())); err != nil {
				t.Fatal(err)
			}
			brought, err := FetchBack(context.Background(), fx.repo, backBox, file, r.Refs)
			if err == nil {
				t.Errorf("FetchBack took the corrupt bundle and named %q", linesOf(brought))
			}
			if got := backBranches(t, fx.repo); len(got) != 0 {
				t.Errorf("branches made from a corrupt bundle: %v", got)
			}
			checkHostUntouched(t, fx)
		})
	}
}

func TestFetchBackRefusesABadBoxID(t *testing.T) {
	for _, id := range []string{"", "1A2B3C4D", "1a2b3c4", "1a2b3c4d/x", "../../../x"} {
		if _, err := FetchBack(context.Background(), t.TempDir(), id, "x.bundle", nil); err == nil {
			t.Errorf("FetchBack took the box id %q", id)
		}
	}
}

// newBackRepos makes n repositories under one directory, each with main at one
// commit and the clone for backBox made of it, as newBackFixture makes one. It
// gives the manifest of the clones, each at its repository's path in the box,
// and the directory branch-back writes into.
func newBackRepos(t *testing.T, n int) (Manifest, string) {
	t.Helper()
	gitEnv(t)
	root := t.TempDir()
	slots := &ObjectSlots{}
	m := Manifest{Box: backBox}
	for i := range n {
		repo := filepath.Join(root, "app"+strconv.Itoa(i))
		gitRun(t, root, "init", "--quiet", "-b", "main", repo)
		commit(t, repo, "a.txt", "one")
		rc, err := MakeClone(context.Background(), backBox, repo, filepath.Join(root, "clone"+strconv.Itoa(i)), slots, "")
		if err != nil {
			t.Fatal(err)
		}
		hostAlternates(t, rc)
		rc.Path = rc.Clone // in the box, the clone is at its repository's path
		m.Repos = append(m.Repos, rc)
	}
	out := filepath.Join(root, "out")
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	return m, out
}

// TestBranchBackRunsTheRepositoriesInOrder is several repositories, one of
// which has work the box left, wherever it is in the manifest. Each repository
// gets the result a sequential run gives it, and the results are in the order
// of the manifest.
func TestBranchBackRunsTheRepositoriesInOrder(t *testing.T) {
	const n = 6
	for _, changed := range []int{0, 3, n - 1} {
		t.Run("work in repository "+strconv.Itoa(changed), func(t *testing.T) {
			m, out := newBackRepos(t, n)
			writeFile(t, m.Repos[changed].Clone, "a.txt", "two")
			want := make([]BackResult, n)
			for i, rc := range m.Repos {
				want[i] = BackResult{Path: rc.Path, Refs: []BackRef{}}
			}
			res, err := BranchBack(context.Background(), backBox, m, out)
			if err != nil {
				t.Fatal(err)
			}
			// The box's commit is made by branch-back, so its name is read after.
			rc := m.Repos[changed]
			want[changed] = BackResult{
				Path:      rc.Path,
				Committed: []string{rc.Clone},
				Bundle:    strconv.Itoa(changed) + ".bundle",
				Refs:      []BackRef{{Name: "main", Ref: "refs/heads/main", OID: gitRun(t, rc.Clone, "rev-parse", "main"), Commits: 1}},
			}
			if !reflect.DeepEqual(res, want) {
				t.Errorf("BranchBack gave %+v, want %+v", res, want)
			}
			checkResultFile(t, out, res)
			for i := range n {
				_, err := os.Stat(filepath.Join(out, strconv.Itoa(i)+".bundle"))
				if (err == nil) != (i == changed) {
					t.Errorf("bundle of repository %d: stat error %v, want a bundle only for the changed one", i, err)
				}
			}
		})
	}
}

// TestBranchBackReportsTheFirstFailure is repositories that fail, some of them
// at once: the error is the one for the first failing repository in the order
// of the manifest, and no result.json is written.
func TestBranchBackReportsTheFirstFailure(t *testing.T) {
	cases := []struct {
		name   string
		broken []int // the repositories whose clone is removed before branch-back
		first  int   // the repository whose failure is reported
	}{
		{name: "one repository fails", broken: []int{3}, first: 3},
		{name: "two fail: the first in order is reported", broken: []int{4, 1}, first: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, out := newBackRepos(t, 5)
			for _, i := range tc.broken {
				if err := os.RemoveAll(m.Repos[i].Clone); err != nil {
					t.Fatal(err)
				}
			}
			res, err := BranchBack(context.Background(), backBox, m, out)
			want := "branch-back of " + m.Repos[tc.first].Path + ": "
			if err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("BranchBack gave %+v, %v; want an error starting %q", res, err, want)
			}
			if res != nil {
				t.Errorf("BranchBack gave results %+v with its error, want none", res)
			}
			if _, err := os.Stat(filepath.Join(out, "result.json")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("result.json after a failure: stat error %v, want none", err)
			}
		})
	}
}

func TestRevisionsNameTheSameCommits(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "app")
	gitRun(t, root, "init", "--quiet", "-b", "main", repo)
	c1 := commit(t, repo, "a.txt", "1")
	commit(t, repo, "a.txt", "2")
	c3 := commit(t, repo, "a.txt", "3")
	cases := []struct {
		name    string
		targets []string
		limit   int // past this many targets, standard input
		want    string
	}{
		{name: "targets in the arguments", targets: []string{c1}, limit: 1000, want: "2"},
		{name: "targets on standard input", targets: []string{c1}, limit: 0, want: "2"},
		{name: "no targets", limit: 1000, want: "3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, stdin := revisions([]string{c3}, tc.targets, tc.limit)
			out, err := gitRawIn(ctx, repo, nil, stdin, append([]string{"rev-list", "--count"}, args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(string(out)); got != tc.want {
				t.Errorf("count = %s, want %s", got, tc.want)
			}
		})
	}
}
