package a2a

// PROTOTYPE (peer-proto, gap three): what the main agent is told it has
// in motion. A created peer's conversation whose task is held is one
// item of the main agent's: the mirrored task, kind peer, named
// <peer>/<conversation>, under the id task_cancel takes. What the peer
// itself started is the peer's: each run of a conversation is marked
// with the conversation's spawn ID (extension.WithOwner, in record), a
// tool that lists its work carries the mark (extension.Moving.Owner),
// and the session leaves marked work out of the main agent's note. A
// task sub-agent's run is not marked, so what it starts stays the main
// conversation's, as before.

import (
	"cmp"
	"slices"

	"github.com/ChristopherDavenport/dax/extension"
)

// moving lists the mirrored tasks still running, oldest first, for the
// session's background note (extension.Env.InMotion).
func (c *peerSet) moving() []extension.Moving {
	mirrors := c.mirrored()
	slices.SortFunc(mirrors, func(a, b *mirror) int {
		if n := a.started.Compare(b.started); n != 0 {
			return n
		}
		return cmp.Or(cmp.Compare(a.peer, b.peer), cmp.Compare(a.label, b.label))
	})
	out := make([]extension.Moving, 0, len(mirrors))
	for _, m := range mirrors {
		out = append(out, extension.Moving{
			Kind: "peer", ID: m.task.ID(), What: m.peer + "/" + m.label,
			Started: m.started, State: "running", Task: true,
		})
	}
	return out
}
