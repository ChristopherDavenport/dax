package boxplace

// This file names the containers an older dax's box host left: dax no longer
// runs that host, and only says they are there.

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentworkspace/container"
)

// oldHostTimeout bounds the look for the old box host's containers.
const oldHostTimeout = 5 * time.Second

// oldHostFormat lists each container's name and the labels the old box host
// put on one: a box's own, its egress sidecar's and an MCP unit's. A place and
// its units carry none of them.
const oldHostFormat = `{{.Names}}\t{{.Label "dax.box"}}\t{{.Label "dax.box.proxy"}}\t{{.Label "dax.box.of"}}`

// oldHost says, in one line, the containers the old box host left, running or
// not, and the docker command that removes them. It removes none. A docker
// that fails, that answers nothing or that takes longer than oldHostTimeout
// says nothing.
func oldHost(ctx context.Context, o Options, say func(string)) {
	ctx, cancel := context.WithTimeout(ctx, oldHostTimeout)
	defer cancel()
	d := o.Docker
	if d == nil {
		d = container.CLI{}
	}
	var out bytes.Buffer
	exit, err := d.Run(ctx, []string{"ps", "-a", "--format", oldHostFormat}, nil, &out, nil)
	if err != nil || exit != 0 {
		return
	}
	var names []string
	for _, line := range strings.Split(out.String(), "\n") {
		name, labels, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok && strings.TrimSpace(labels) != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return
	}
	say("box: containers of an older dax's box host are still here, and dax does not remove them; to remove them: docker rm -f " + strings.Join(names, " "))
}
