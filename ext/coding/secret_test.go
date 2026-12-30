package coding_test

import (
	"testing"

	"github.com/ChristopherDavenport/dax/ext/coding"
)

func TestLooksSecret(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{
		".env": true, "a/b/.env.local": true, ".ENV": true, "deploy/server.pem": true, "id_rsa": true,
		"my-Secret-notes.txt": true, "secrets/a.txt": true, ".aws": true, ".aws/config": true, "home/.ssh/known_hosts": true,
		".kube/config": true, "x/.docker/config.json": true,
		".kube": false, "config": false, "docker/config.json": false, "node_modules": false, "env": false, "a/environment.go": false, "": false,
	} {
		if got := coding.LooksSecret(path); got != want {
			t.Errorf("LooksSecret(%q) = %v, want %v", path, got, want)
		}
	}
}
