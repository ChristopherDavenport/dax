package boxplace

import (
	"errors"
	"slices"
	"strings"
	"testing"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
)

// The advice for a persistent place another dax made is something the user
// can do: copy that dax out of the container and run it.
func TestTheAdviceForAnotherDaxsPlace(t *testing.T) {
	const older = "box: the persistent place place-1 was made by an older dax, whose tools are not this one's. To keep its work, copy that dax out with `docker exec c1 cat /usr/local/bin/workspace-offer > <file> && chmod +x <file>`, write a config file holding only {\"box\":{\"lifetime\":\"persistent\",\"mode\":\"rw\"}}, run `<file> --config <that file> --box` in this directory, then /return or /abandon the place there. Nothing in the place was changed. If that fails, see docs/sandbox.md."
	if got := anotherDax("dax", "place-1", "c1", "", agentworkspace.ModeRW, nil).Error(); got != older {
		t.Errorf("an older dax:\n%s\nwant\n%s", got, older)
	}
	cause := errors.New("make place: the place's offering's tool \"read\" is not the one this server relays")
	got := anotherDax("dax", "place-1", "", "v0.0.80", "", cause)
	for _, want := range []string{"made by dax v0.0.80, whose", "docker exec <the place's container> cat ", `"mode":"clone"}}`, "see docs/sandbox.md. The cause: make place: "} {
		if !strings.Contains(got.Error(), want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
	if !errors.Is(got, cause) {
		t.Errorf("the cause is lost: %v", got)
	}
}

// A persistent place keeps the binary of the dax that made it mounted, so
// after an upgrade its offering may have no workspace-mcp command: it is
// refused with the advice. Another version that has the command is taken,
// and a make that then fails is explained by it; one of this version, or one
// whose version nothing learned, is not.
func TestAPersistentPlaceOfAnotherDax(t *testing.T) {
	failed := errors.New("make place: it did not serve")
	place := agentworkspace.Made{ID: "place-1", Descriptor: agentworkspace.Descriptor{Instance: "c1"}}
	for _, tc := range []struct {
		name    string
		out     string
		err     error
		refused bool
		by      string // who Explain says made it; "" leaves the error alone
	}{
		{name: "this dax's", out: "dax workspace-mcp v1\n"},
		{name: "another version's", out: "WARNING: something of docker's\ndax workspace-mcp v0.9\n", by: "dax v0.9"},
		{name: "a version no terminal is given", out: "dax workspace-mcp \x1b[2J\n", by: "dax of another version"},
		{name: "an older dax's", out: "dax: unknown command \"workspace-mcp\" for \"dax\"\n", err: errors.New("exit status 1"), refused: true},
		{name: "a docker that failed", out: "Cannot connect to the Docker daemon", err: errors.New("exit status 1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var learned FoundPlace
			var said []string
			o := options(t)
			o.Found, o.Say = &learned, func(line string) { said = append(said, line) }
			b, _, err := serverOptions(o, ServerSettings{Name: "dax", Version: "v1"})
			if err != nil {
				t.Fatal(err)
			}
			err = b.Found(place, tc.out, tc.err)
			if tc.refused {
				if want := anotherDax("dax", "place-1", "c1", "", "", nil).Error(); err == nil || err.Error() != want {
					t.Errorf("Found = %v; want %q", err, want)
				}
				return
			}
			if err != nil {
				t.Errorf("Found = %v; want the place taken", err)
			}
			// Another version is said once, and only that.
			var line []string
			if tc.by != "" {
				line = []string{"box: the persistent place place-1 was made by " + tc.by + " and runs its tools and their safety checks, not this dax's: return or abandon it (/return or /abandon) and make a new one to get these"}
			}
			if !slices.Equal(said, line) {
				t.Errorf("said %q, want %q", said, line)
			}
			explained := learned.Explain(failed)
			switch {
			case tc.by == "" && explained != failed:
				t.Errorf("Explain = %v, want the error as it was", explained)
			case tc.by != "" && explained.Error() != anotherDax("dax", "place-1", "c1", strings.TrimPrefix(tc.by, "dax "), "", failed).Error():
				t.Errorf("Explain = %v, want it made by %s", explained, tc.by)
			}
			// The next place found is judged by itself.
			if b.Found(place, "dax workspace-mcp v1\n", nil); learned.Explain(failed) != failed {
				t.Error("what was learned of a place is said of the next")
			}
		})
	}
}
