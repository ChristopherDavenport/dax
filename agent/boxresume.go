package agent

import (
	"context"
	"encoding/json"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"

	"github.com/ChristopherDavenport/dax/internal/box"
)

// BoxBroughtBack is what the finishes of session id's clone boxes brought
// back, as its dax.box entries recorded them: one branch for each
// repository, the last entry naming it winning, in the order the
// repositories were first named. The store at root is opened read-only,
// so it takes no session lock and may run before the session is resumed.
// A store or session with no such entry gives none.
func BoxBroughtBack(ctx context.Context, root, id string) ([]box.Brought, error) {
	if root == "" || id == "" || !cas.IsStore(root) {
		return nil, nil
	}
	store, err := readOnly(root)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	sess, err := store.Read(ctx, id)
	if err != nil {
		return nil, err
	}
	return broughtOf(sess), nil
}

// broughtOf reads the dax.box entries on sess's path to its leaf, as
// BoxBroughtBack describes.
func broughtOf(sess *agentsession.Session) []box.Brought {
	var (
		order []string
		last  = map[string]box.Brought{}
	)
	for _, e := range sess.Path(sess.Leaf()) {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != boxNS {
			continue
		}
		var r box.Result
		if json.Unmarshal(c.Data, &r) != nil {
			continue
		}
		for _, b := range r.Brought {
			if b.Repo == "" || b.Branch == "" {
				continue
			}
			if _, seen := last[b.Repo]; !seen {
				order = append(order, b.Repo)
			}
			last[b.Repo] = b
		}
	}
	out := make([]box.Brought, 0, len(order))
	for _, repo := range order {
		out = append(out, last[repo])
	}
	return out
}
