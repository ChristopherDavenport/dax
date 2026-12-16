package boxplace

import (
	"context"
	"testing"
	"time"

	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// The containers an older dax's box host made are named in one line with the
// command that removes them, and dax removes none. A docker with nothing to
// say says nothing.
func TestOldHost(t *testing.T) {
	const listed = "dax-app-1\t1\t\t\n" +
		"dax-app-1-proxy\t\tdax-app-1\t\n" +
		"dax-app-1-gh\t\t\tdax-app-1\n" +
		"postgres\t\t\t\n"
	const want = "box: containers of an older dax's box host are still here, and dax does not remove them; to remove them: docker rm -f dax-app-1 dax-app-1-proxy dax-app-1-gh"
	for _, tc := range []struct {
		name string
		d    *unitDocker
		cut  bool
		want string
	}{
		{name: "a box, its sidecar and a unit, beside another", d: &unitDocker{listed: listed}, want: want},
		{name: "no containers", d: &unitDocker{}},
		{name: "only others", d: &unitDocker{listed: "postgres\t\t\t\n"}},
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
	o := unitOptions(t, &unitDocker{listed: "dax-app-1\t1\t\t\n"})
	said := make(chan string, 8)
	srv, err := NewServer(context.Background(), o, ServerSettings{Name: "dax", Version: "test", Sets: []toolset.Builder{toolset.Standard()}, Warn: func(line string) { said <- line }})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	select {
	case line := <-said:
		if want := "box: containers of an older dax's box host are still here, and dax does not remove them; to remove them: docker rm -f dax-app-1"; line != want {
			t.Errorf("said %q, want %q", line, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nothing said")
	}
}
