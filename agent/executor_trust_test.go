package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/workspace-mcp/connect"
)

// Made is for a place the program made and serves itself: the entries of a
// command, a URL and ssh, which have an Address, are refused with it before
// anything is connected to, and so is ServerFailure.
func TestAWorkspaceWithAnAddressRefusesMade(t *testing.T) {
	ctx := context.Background()
	fakeSSH(t)
	command, err := CommandWorkspace([]string{"true"}, LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	target, err := connect.ParseSSH("ssh://box/srv")
	if err != nil {
		t.Fatal(err)
	}
	overSSH, err := SSHWorkspace(target, SSHOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const (
		made    = "Made is for a place this program made, which has no Address"
		failure = "ServerFailure is for a server this program serves itself, which has no Address"
	)
	for _, tc := range []struct {
		name string
		w    Workspace
	}{
		{"a command", command},
		{"a URL", URLWorkspace("http://127.0.0.1:1/mcp")},
		{"ssh", overSSH},
	} {
		for _, r := range []struct {
			what string
			set  func(*Workspace)
			want string
		}{
			{"Made", func(w *Workspace) { w.Made = true }, made},
			{"ServerFailure", func(w *Workspace) { w.ServerFailure = func(string) error { return nil } }, failure},
		} {
			t.Run(tc.name+", "+r.what, func(t *testing.T) {
				w := tc.w
				r.set(&w)
				ex, err := OpenWorkspace(ctx, w, testClient)
				if err == nil || !strings.Contains(err.Error(), r.want) {
					if ex != nil {
						ex.Close()
					}
					t.Fatalf("err = %v, want it to say %q", err, r.want)
				}
			})
		}
	}
}
