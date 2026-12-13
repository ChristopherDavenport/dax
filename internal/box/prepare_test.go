package box

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// rootful is docker info of a root docker on a Linux machine.
const rootful = `{"SecurityOptions":["name=seccomp"],"OperatingSystem":"Ubuntu 24.04"}`

// cloneProject is a repository with what a clone must handle: a tracked
// file, a subdirectory, and ignored entries of each kind: a directory with a
// file in it, a small file, a file over 1 MiB, and a nested repository. It
// returns the project's top (resolved) and its subdirectory.
func cloneProject(t *testing.T) (top, sub string) {
	t.Helper()
	gitEnv(t)
	top = filepath.Join(t.TempDir(), "proj")
	gitRun(t, filepath.Dir(top), "init", "--quiet", "-b", "main", top)
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(top, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "node_modules/\n.env\nbig.bin\nvendored/\n")
	write("main.go", "package main\n")
	write("sub/inner.go", "package sub\n")
	gitRun(t, top, "add", ".")
	gitRun(t, top, "commit", "--quiet", "-m", "start")
	write("node_modules/pkg/index.js", "module.exports = 1\n")
	write(".env", "TOKEN=x\n")
	if err := os.WriteFile(filepath.Join(top, "big.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(top, "big.bin"), 1<<20+1); err != nil {
		t.Fatal(err)
	}
	write("vendored/README", "a repository of its own\n")
	gitRun(t, filepath.Join(top, "vendored"), "init", "--quiet")
	top, err := filepath.EvalSymlinks(top)
	if err != nil {
		t.Fatal(err)
	}
	return top, filepath.Join(top, "sub")
}

// TestPrepareClone is the clone of a project started in a subdirectory: its
// mounts in order, the overlay of the ignored directory, the copied small
// file, the nested repository and the big file left out, and the manifest.
func TestPrepareClone(t *testing.T) {
	top, sub := cloneProject(t)
	const box = "dax-app-12345678"
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
	c := &Client{Runner: f}
	p, err := c.PrepareClone(context.Background(), box, sub, stateDir, "golang:1.26-bookworm", nil)
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}

	clone := filepath.Join(stateDir, "clones", "0")
	if p.Workdir != sub {
		t.Errorf("Workdir = %s, want %s", p.Workdir, sub)
	}
	want := []Mount{
		{Source: clone, Target: top},
		{Source: filepath.Join(top, ".git", "objects"), Target: ObjectsMount + "/0", ReadOnly: true},
		{Volume: true, Source: box + "-ov-0", Target: filepath.Join(top, "node_modules")},
	}
	if !reflect.DeepEqual(p.Mounts, want) {
		t.Errorf("Mounts = %+v, want %+v", p.Mounts, want)
	}
	if n := len(filterVerb(f.allCalls(), "volume create")); n != 1 {
		t.Errorf("volume create %d times, want once per ignored directory: 1", n)
	}
	if fi, err := os.Stat(filepath.Join(clone, "node_modules")); err != nil || !fi.IsDir() {
		t.Errorf("the mount point is not made in the clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(clone, "node_modules", "pkg", "index.js")); !os.IsNotExist(err) {
		t.Errorf("the overlaid directory's file is in the clone: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(clone, ".env")); err != nil || string(got) != "TOKEN=x\n" {
		t.Errorf("the small ignored file is not copied in: %q, %v", got, err)
	}
	for _, rel := range []string{"big.bin", "vendored"} {
		if _, err := os.Stat(filepath.Join(clone, rel)); !os.IsNotExist(err) {
			t.Errorf("%s is in the clone: %v", rel, err)
		}
	}
	notes := strings.Join(p.Notes, "\n")
	for _, w := range []string{"vendored is a repository of its own", "big.bin is not copied"} {
		if !strings.Contains(notes, w) {
			t.Errorf("notes lack %q:\n%s", w, notes)
		}
	}

	m, err := ReadManifest(stateDir)
	if err != nil {
		t.Fatalf("the manifest: %v", err)
	}
	if m.Box != box || m.Image != "golang:1.26-bookworm" || !reflect.DeepEqual(m.Volumes, []string{box + "-ov-0"}) {
		t.Errorf("manifest = %+v", m)
	}
	if len(m.Repos) != 1 || m.Repos[0].Path != top || m.Repos[0].Clone != clone {
		t.Errorf("manifest repos = %+v, want the clone of %s at %s", m.Repos, top, clone)
	}
	if !reflect.DeepEqual(p.Manifest, m) {
		t.Errorf("Prepared.Manifest = %+v, want the one written %+v", p.Manifest, m)
	}
	if refs := gitRun(t, top, "for-each-ref", "refs/dax/"+box+"/"); refs == "" {
		t.Error("the repository is not pinned for the box")
	}
}

// TestPrepareCloneCapsOverlays is the overlays' limit: the first 64
// ignored directories in path order are overlays, and the rest are noted.
func TestPrepareCloneCapsOverlays(t *testing.T) {
	gitEnv(t)
	top := filepath.Join(t.TempDir(), "proj")
	gitRun(t, filepath.Dir(top), "init", "--quiet", "-b", "main", top)
	if err := os.WriteFile(filepath.Join(top, ".gitignore"), []byte("d*/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, top, "add", ".gitignore")
	gitRun(t, top, "commit", "--quiet", "-m", "start")
	for i := range 65 {
		dir := filepath.Join(top, fmt.Sprintf("d%02d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	top, err := filepath.EvalSymlinks(top)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
	p, err := (&Client{Runner: f}).PrepareClone(context.Background(), "dax-app-12345678", top, stateDir, "img", nil)
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	if n := len(filterVerb(f.allCalls(), "volume create")); n != maxOverlays {
		t.Errorf("%d overlays, want %d", n, maxOverlays)
	}
	if len(p.Mounts) != 2+maxOverlays {
		t.Errorf("%d mounts, want the clone, the object directory and %d overlays", len(p.Mounts), maxOverlays)
	}
	if last := p.Mounts[len(p.Mounts)-1]; last.Target != filepath.Join(top, "d63") {
		t.Errorf("the last overlay is %s, want d63 in path order", last.Target)
	}
	if notes := strings.Join(p.Notes, "\n"); !strings.Contains(notes, "d64 is not in the box") {
		t.Errorf("notes lack the overlay left out:\n%s", notes)
	}
}

// TestPrepareCloneRefuses is what PrepareClone refuses before it makes
// anything: no repository, a rootless docker, Docker Desktop.
func TestPrepareCloneRefuses(t *testing.T) {
	_, sub := cloneProject(t)
	for _, tc := range []struct {
		name string
		dir  string
		info string
		err  string
	}{
		{name: "not a repository", dir: t.TempDir(), info: rootful, err: "is not in a git repository: git init it, or ask files rw (box.files)"},
		{name: "rootless docker", dir: sub, info: `{"SecurityOptions":["name=rootless"],"OperatingSystem":"Ubuntu 24.04"}`, err: "rootless"},
		{name: "Docker Desktop", dir: sub, info: `{"SecurityOptions":[],"OperatingSystem":"Docker Desktop"}`, err: "Docker Desktop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := filepath.Join(t.TempDir(), "state")
			f := &fake{answers: map[string][]answer{"info": {{out: tc.info}}}}
			_, err := (&Client{Runner: f}).PrepareClone(context.Background(), "dax-app-12345678", tc.dir, stateDir, "img", nil)
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("PrepareClone error = %v, want one naming %q", err, tc.err)
			}
			if _, err := os.Stat(filepath.Join(stateDir, "clones")); !os.IsNotExist(err) {
				t.Errorf("a clone directory is left behind: %v", err)
			}
		})
	}
}

// TestPrepareCloneCleansUp is a failure after the clone is made: the
// overlay volume's creation fails, and the clones, the overlay directories
// and the repository's pins are all removed.
func TestPrepareCloneCleansUp(t *testing.T) {
	top, sub := cloneProject(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{
		"info":          {{out: rootful}},
		"volume create": {{err: errors.New("no volume for you")}},
	}}
	_, err := (&Client{Runner: f}).PrepareClone(context.Background(), "dax-app-12345678", sub, stateDir, "img", nil)
	if err == nil || !strings.Contains(err.Error(), "no volume for you") {
		t.Fatalf("PrepareClone error = %v, want the overlay's", err)
	}
	for _, rel := range []string{"clones", "overlays"} {
		if _, err := os.Stat(filepath.Join(stateDir, rel)); !os.IsNotExist(err) {
			t.Errorf("%s is left behind: %v", rel, err)
		}
	}
	if refs := gitRun(t, top, "for-each-ref", "refs/dax/dax-app-12345678/"); refs != "" {
		t.Errorf("the pins are left behind: %s", refs)
	}
}

// TestResumeFrom is the branch a clone of top starts from: the last of the
// resumed branches that names top, when the repository still has it.
func TestResumeFrom(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	top := filepath.Join(root, "app")
	gitRun(t, root, "init", "--quiet", "-b", "main", top)
	commit(t, top, "a.txt", "one")
	gitRun(t, top, "branch", "dax/aaaaaaaa/main")
	gitRun(t, top, "branch", "dax/bbbbbbbb/feat")
	const gone = "dax/cccccccc/main"
	goneNote := top + ": " + gone + " is gone (deleted or merged); started from HEAD"
	other := filepath.Join(root, "other")
	for _, tc := range []struct {
		name   string
		resume []ResumeBranch
		from   string // the branch the clone starts from, "" for HEAD
		note   string
	}{
		{name: "nothing to resume"},
		{
			name:   "a branch the repository has",
			resume: []ResumeBranch{{Repo: top, Branch: "dax/aaaaaaaa/main"}},
			from:   "dax/aaaaaaaa/main",
			note:   top + ": starts from dax/aaaaaaaa/main",
		},
		{
			name:   "the last entry for the repository wins",
			resume: []ResumeBranch{{Repo: top, Branch: "dax/aaaaaaaa/main"}, {Repo: top, Branch: "dax/bbbbbbbb/feat"}},
			from:   "dax/bbbbbbbb/feat",
			note:   top + ": starts from dax/bbbbbbbb/feat",
		},
		{
			name:   "another repository's entry is ignored",
			resume: []ResumeBranch{{Repo: other, Branch: "dax/aaaaaaaa/main"}},
		},
		{
			name:   "a branch the repository lost starts from HEAD",
			resume: []ResumeBranch{{Repo: top, Branch: gone}},
			note:   goneNote,
		},
		{
			name:   "the last entry decides, even when an earlier one exists",
			resume: []ResumeBranch{{Repo: top, Branch: "dax/aaaaaaaa/main"}, {Repo: top, Branch: gone}},
			note:   goneNote,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, note, err := resumeFrom(ctx, top, tc.resume)
			if err != nil {
				t.Fatal(err)
			}
			if from != tc.from || note != tc.note {
				t.Errorf("resumeFrom = %q, %q; want %q, %q", from, note, tc.from, tc.note)
			}
		})
	}
}

// TestPrepareCloneStartsFromAResumedBranch is the clone a resumed session
// gets: its HEAD is the branch the session brought back, and the session is
// told where the clone starts.
func TestPrepareCloneStartsFromAResumedBranch(t *testing.T) {
	top, sub := cloneProject(t)
	gitRun(t, top, "branch", "dax/aaaaaaaa/main")
	const box = "dax-app-12345678"
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
	resume := []ResumeBranch{{Repo: top, Branch: "dax/aaaaaaaa/main"}}
	p, err := (&Client{Runner: f}).PrepareClone(context.Background(), box, sub, stateDir, "golang:1.26-bookworm", resume)
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	clone := filepath.Join(stateDir, "clones", "0")
	// The clone's objects are at box paths, so read its HEAD as a file.
	head, err := os.ReadFile(filepath.Join(clone, ".git", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(head)); got != "ref: refs/heads/dax/aaaaaaaa/main" {
		t.Errorf("clone HEAD = %q, want the resumed branch", got)
	}
	if notes := strings.Join(p.Notes, "\n"); !strings.Contains(notes, top+": starts from dax/aaaaaaaa/main") {
		t.Errorf("notes lack the start:\n%s", notes)
	}
}

// allCalls is every call the fake received, in order.
func (f *fake) allCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.calls...)
}
