package boxplace

// This file names the containers an older dax's box host left: dax no longer
// runs that host, and only says they are there.

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentworkspace/container"
)

// oldHostTimeout bounds the look for the old box host's containers.
const oldHostTimeout = 5 * time.Second

// placeLabel is the docker label agentworkspace's container package puts on
// every container it runs, a place and every egress sidecar among them. The
// package exports no name for it; its OwnerLabel is this with ".owner".
const placeLabel = "io.github.christopherdavenport.agentworkspace.container"

// oldHostFormat lists each container's name, the labels the old box host put
// on one (a box's own, its egress sidecar's and an MCP unit's), and the labels
// of a place and of a unit beside one. A container's labels include its
// image's, so an image committed from an old box carries the old labels into
// every place and unit made from it: the last two tell those apart. Each is
// JSON, so that a label an image chose, which may hold a tab or a newline,
// cannot pass for another container's line.
const oldHostFormat = `{{json .Names}}\t{{json (.Label "dax.box")}}\t{{json (.Label "dax.box.proxy")}}\t{{json (.Label "dax.box.of")}}\t{{json (.Label "` + placeLabel + `")}}\t{{json (.Label "` + unitLabel + `")}}`

// containerName is what docker takes as a container's name: the names go into
// a command the person may copy.
var containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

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
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) != 6 {
			continue
		}
		var f [6]string
		bad := false
		for i, field := range fields {
			bad = bad || json.Unmarshal([]byte(field), &f[i]) != nil
		}
		name, box, proxy, of, place, unit := f[0], f[1], f[2], f[3], f[4], f[5]
		if bad || !containerName.MatchString(name) {
			continue
		}
		if place != "" || unit != "" {
			continue
		}
		if box == "1" || proxy != "" || of != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return
	}
	say("box: containers of an older dax's box host are still here, and dax does not remove them. The project's files are not in them, and dax's docs/sandbox.md says how to remove their networks and state directories. Once no older dax uses them, remove them with: docker rm -f " + strings.Join(names, " "))
}
