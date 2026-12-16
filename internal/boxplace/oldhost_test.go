package boxplace

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// listedContainer is one container as `docker ps --format` sees it.
type listedContainer struct {
	name   string
	labels map[string]string
}

func (c listedContainer) Names() string         { return c.name }
func (c listedContainer) Label(k string) string { return c.labels[k] }

// psLines is what docker writes for cs under oldHostFormat: a Go template
// whose `\t` docker reads as a tab.
func psLines(t *testing.T, cs ...listedContainer) string {
	t.Helper()
	tmpl, err := template.New("ps").Funcs(template.FuncMap{"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	}}).Parse(strings.ReplaceAll(oldHostFormat, `\t`, "\t") + "\n")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, c := range cs {
		if err := tmpl.Execute(&out, c); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

const oldHostLine = "box: containers of an older dax's box host are still here, and dax does not remove them. The project's files are not in them, and dax's docs/sandbox.md says how to remove their networks and state directories. Once no older dax uses them, remove them with: docker rm -f "

// The containers an older dax's box host made are named in one line with the
// command that removes them, and dax removes none. A place or a unit made from
// an image that carries the old labels is not one of them. A docker with
// nothing to say says nothing.
func TestOldHost(t *testing.T) {
	// The place label is agentworkspace's, which exports only the one built on
	// it.
	if container.OwnerLabel != placeLabel+".owner" {
		t.Fatalf("placeLabel %q is not the label of %q", placeLabel, container.OwnerLabel)
	}
	ctr := func(name string, kv ...string) listedContainer {
		c := listedContainer{name: name, labels: map[string]string{}}
		for i := 0; i < len(kv); i += 2 {
			c.labels[kv[i]] = kv[i+1]
		}
		return c
	}
	old := []listedContainer{
		ctr("dax-app-1", "dax.box", "1"),
		ctr("dax-app-1-proxy", "dax.box.proxy", "dax-app-1"),
		ctr("dax-app-1-gh", "dax.box.of", "dax-app-1"),
		ctr("postgres"),
	}
	const want = oldHostLine + "dax-app-1 dax-app-1-proxy dax-app-1-gh"
	for _, tc := range []struct {
		name string
		d    *unitDocker
		cut  bool
		want string
	}{
		{name: "a box, its sidecar and a unit, beside another", d: &unitDocker{listed: psLines(t, old...)}, want: want},
		{name: "no containers", d: &unitDocker{}},
		{name: "only others", d: &unitDocker{listed: psLines(t, ctr("postgres"))}},
		{name: "a place and its sidecar from an image committed from an old box", d: &unitDocker{listed: psLines(t,
			ctr("agentworkspace-checkout-1", "dax.box", "1", placeLabel, "1"),
			ctr("agentworkspace-checkout-1-proxy", "dax.box.of", "dax-app-1", placeLabel, "1"),
		)}},
		{name: "a unit from an image committed from an old box", d: &unitDocker{listed: psLines(t,
			ctr("dax-unit-1", "dax.box.of", "dax-app-1", unitLabel, "dax"),
		)}},
		{name: "a label of the person's own with another value", d: &unitDocker{listed: psLines(t, ctr("mine", "dax.box", "yes"))}},
		{name: "a label that holds a line of its own", d: &unitDocker{listed: psLines(t,
			ctr("theirs", "dax.box", "no\n\"postgres\"\t\"1\"\t\"\"\t\"\"\t\"\"\t\"\""),
		)}},
		{name: "a name docker would not take", d: &unitDocker{listed: psLines(t, ctr("a; rm -rf b", "dax.box", "1"))}},
		{name: "docker fails", d: &unitDocker{failList: "cannot connect"}},
		{name: "docker does not answer", d: &unitDocker{hangList: true}, cut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cut {
				time.AfterFunc(50*time.Millisecond, cancel)
			}
			var said string
			oldHost(ctx, Options{Docker: tc.d}, func(line string) { said += line })
			if said != tc.want {
				t.Errorf("said %q, want %q", said, tc.want)
			}
			if n := tc.d.count("rm"); n != 0 {
				t.Errorf("%d containers removed", n)
			}
		})
	}
}

// A box server's start names them in the background.
func TestTheServerNamesTheOldHostsContainers(t *testing.T) {
	o := unitOptions(t, &unitDocker{listed: psLines(t, listedContainer{name: "dax-app-1", labels: map[string]string{"dax.box": "1"}})})
	said := make(chan string, 8)
	srv, err := NewServer(context.Background(), o, ServerSettings{Name: "dax", Version: "test", Sets: []toolset.Builder{toolset.Standard()}, Warn: func(line string) { said <- line }})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	select {
	case line := <-said:
		if want := oldHostLine + "dax-app-1"; line != want {
			t.Errorf("said %q, want %q", line, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nothing said")
	}
}
