package boxplace

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// TestPrepareImage: an image docker has is not pulled or built; one it
// does not have is pulled, or built when a Build is given, and a pull
// that fails is the error.
func TestPrepareImage(t *testing.T) {
	const image = "golang:1.26-bookworm"
	build := boxconfig.Build{Base: "golang:1.26-bookworm", Run: []string{"go install x@1"}}
	present := []reply{{out: "sha256:abc"}}
	absent := []reply{{err: errors.New("no such image")}}
	for _, tc := range []struct {
		name    string
		image   string
		build   *boxconfig.Build
		answers map[string][]reply
		verbs   []string
		start   string // a Starting message's start, "" for none
		err     string
	}{
		{name: "present: nothing pulled", image: image, answers: map[string][]reply{"image inspect": present}, verbs: []string{"image inspect"}},
		{name: "absent: pulled", image: image, answers: map[string][]reply{"image inspect": absent}, verbs: []string{"image inspect", "pull"}, start: "pulling " + image},
		{name: "pull fails", image: image, answers: map[string][]reply{"image inspect": absent, "pull": {{err: errors.New("denied")}}}, verbs: []string{"image inspect", "pull"}, start: "pulling " + image, err: "pull " + image + ": denied"},
		{name: "build: built when absent", image: build.Tag("x"), build: &build, answers: map[string][]reply{"image inspect": absent}, verbs: []string{"image inspect", "build"}, start: "building " + build.Tag("x")},
		{name: "build: present, not built", image: build.Tag("x"), build: &build, answers: map[string][]reply{"image inspect": present}, verbs: []string{"image inspect"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: tc.answers}
			var starts []string
			c := &Images{Runner: f, Starting: func(m string) { starts = append(starts, m) }}
			err := c.PrepareImage(context.Background(), tc.image, tc.build)
			switch {
			case tc.err == "" && err != nil:
				t.Fatalf("PrepareImage: %v", err)
			case tc.err != "" && (err == nil || err.Error() != tc.err):
				t.Fatalf("PrepareImage error = %v, want %q", err, tc.err)
			}
			if got := f.verbs(); !slices.Equal(got, tc.verbs) {
				t.Errorf("docker calls = %v, want %v", got, tc.verbs)
			}
			if tc.start == "" {
				if len(starts) != 0 {
					t.Errorf("Starting told %v, want nothing", starts)
				}
			} else if len(starts) != 1 || !strings.HasPrefix(starts[0], tc.start) {
				t.Errorf("Starting told %v, want one starting %q", starts, tc.start)
			}
		})
	}
}

// TestPrepareImagePullArgs: a pull names the image and nothing else; a
// build of a Build with no unit has no unit label.
func TestPrepareImagePullArgs(t *testing.T) {
	f := &fake{answers: map[string][]reply{"image inspect": {{err: errors.New("no such image")}}}}
	c := &Images{Runner: f}
	if err := c.PrepareImage(context.Background(), "node:24", nil); err != nil {
		t.Fatal(err)
	}
	if got, want := f.call("pull"), []string{"pull", "node:24"}; !slices.Equal(got, want) {
		t.Errorf("pull args = %v, want %v", got, want)
	}

	b := boxconfig.Build{Base: "node:24", Run: []string{"a"}}
	f = &fake{answers: map[string][]reply{"image inspect": {{err: errors.New("no such image")}}}}
	c = &Images{Runner: f}
	if err := c.PrepareImage(context.Background(), b.Tag("x"), &b); err != nil {
		t.Fatal(err)
	}
	build := f.call("build")
	if slices.ContainsFunc(build, func(a string) bool { return a == "--label" }) {
		t.Errorf("build args %v name a unit, want none", build)
	}
	if got, want := string(f.stdins["build"]), b.Dockerfile(); got != want {
		t.Errorf("build stdin = %q, want %q", got, want)
	}
}
