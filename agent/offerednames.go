package agent

// The names of the MCP servers workspaces offer. A workspace declares a
// server by a name of its own, which starting it and reading its statement
// take; the session knows it by its final name, which its tools are named
// after (mcp__<final>__<tool>). The two differ when the declared name is a
// configured server's or another offered one's. finalNames decides every
// offered server's final name, once, and the session's header records the
// map of them, so a resumed session names them as it did; a resume that
// decides a name the record does not hold writes the map again. What a name
// meant when a grant was given is read from the same map (movedNames).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/ChristopherDavenport/agentsession"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// sessionLabel is what an offered server of the session's own workspace
// takes after its declared name when that name is taken; a servers
// workspace's takes that workspace's name.
const sessionLabel = "ws"

// headerServerNames is the header member holding the final names of the
// offered servers: [{"from", "name", "as"}], every offered server's the
// session connects, and absent for a session with none. from is "" for the
// session's workspace, else the servers workspace's name.
const headerServerNames = "dax:server_names"

// offeredKey is an offered server as the workspace that offers it knows it:
// from is "" for the session's workspace, else the servers workspace's name,
// and name is the declared one.
type offeredKey struct{ from, name string }

// offeredName is an offered server's two names.
type offeredName struct {
	offeredKey
	final string
}

// sessionNames are those of names the session's workspace offers.
func sessionNames(names []offeredName) []offeredName {
	var out []offeredName
	for _, n := range names {
		if n.from == "" {
			out = append(out, n)
		}
	}
	return out
}

// recordedName is offeredName as the header holds it.
type recordedName struct {
	From string `json:"from"`
	Name string `json:"name"`
	As   string `json:"as"`
}

// offeredList is what one workspace offers: from as offeredKey's, by how a
// message names the workspace, and names, the declared ones, no name twice.
type offeredList struct {
	from, by string
	names    []string
}

// workspaceServers is the servers one workspace offers the session: from and by as
// offeredList's, and servers as offeredServers gives them.
type workspaceServers struct {
	from, by string
	servers  []MCPServer
	// hash identifies the list as the workspace gave it (offeredHash), and
	// address where dax reached the workspace, which trust goes by.
	hash, address string
}

// offeringsOf are the servers a session in ws is offered, in the order their
// names are decided, ws's own and then each servers workspace's of o, and
// those servers workspaces as the session's header records them, whether or
// not the user trusts them (admitOffered).
func offeringsOf(ctx context.Context, o Options, ws workspace.Workspace) ([]workspaceServers, []ServersBeside, error) {
	var lists []workspaceServers
	if sp, ok := ws.(workspace.ServerProvider); ok {
		list, err := offeredServers(ctx, sp, "the workspace", PlacedOffered, where(ws.Descriptor()))
		if err != nil {
			return nil, nil, err
		}
		l := workspaceServers{by: "the workspace", servers: list, hash: offeredHash(sp, list), address: o.sessionAddress(ws)}
		identify(o, l)
		lists = append(lists, l)
	}
	// The servers workspaces', beside them.
	named, err := serversWorkspaces(o)
	if err != nil {
		return nil, nil, err
	}
	var beside []ServersBeside
	for _, b := range named {
		sp, err := checkServersWorkspace(b.ws, ws)
		if err != nil {
			return nil, nil, err
		}
		d := b.ws.Descriptor()
		this := "the servers workspace " + where(d)
		if b.name != config.ServersName || len(named) > 1 {
			this = "the servers workspace " + b.name + " (" + where(d) + ")"
		}
		for _, other := range beside {
			if other.Workspace.Kind == d.Kind && other.Workspace.Ref == d.Ref {
				return nil, nil, fmt.Errorf("%s is the servers workspace %s too; name each once", this, other.Name)
			}
		}
		list, err := offeredServers(ctx, sp, this, PlacedServersWorkspace, where(d))
		if err != nil {
			return nil, nil, err
		}
		rec := ServersBeside{Name: b.name, Workspace: workspace.Descriptor{Kind: d.Kind, Ref: d.Ref, Root: d.Root}, Servers: []string{}}
		for _, m := range list {
			rec.Servers = append(rec.Servers, m.declared)
		}
		beside = append(beside, rec)
		l := workspaceServers{from: b.name, by: this, servers: list, hash: offeredHash(sp, list), address: workspaceAddress(d)}
		identify(o, l)
		lists = append(lists, l)
	}
	return lists, beside, nil
}

// identify gives each server of l the identity a saved grant records.
func identify(o Options, l workspaceServers) {
	for i := range l.servers {
		l.servers[i].offeredID = offeredIdentity(o, l, l.servers[i].declared)
	}
}

// nameOffered gives each server of lists its final name (finalNames), beside
// the configured servers the session connects, and returns every one's two
// names.
func nameOffered(configured []MCPServer, lists []workspaceServers, recorded map[offeredKey]string) ([]offeredName, error) {
	taken := make([]string, len(configured))
	for i, m := range configured {
		taken[i] = m.Name
	}
	offered := make([]offeredList, len(lists))
	for i, l := range lists {
		offered[i] = offeredList{from: l.from, by: l.by}
		for _, m := range l.servers {
			offered[i].names = append(offered[i].names, m.declared)
		}
	}
	names, err := finalNames(taken, offered, recorded)
	if err != nil {
		return nil, err
	}
	final := make(map[offeredKey]string, len(names))
	for _, n := range names {
		final[n.offeredKey] = n.final
	}
	for _, l := range lists {
		for i := range l.servers {
			l.servers[i].Name = final[offeredKey{l.from, l.servers[i].declared}]
		}
	}
	return names, nil
}

// resumedRecord is what the record of the session id in store says of its
// servers: the final names it holds (recordedNames), the servers workspaces
// its header records, whose offered servers a record from before the names
// were kept names, and the tools its path has in force or loaded, which a
// resume starts servers for.
type resumedRecord struct {
	names  map[offeredKey]string
	was    []ServersBeside
	loaded []string
}

// errUnread is a resumed session that could not be read, which the kit says
// in its own words when nothing here needs its record.
var errUnread = errors.New("the session cannot be read")

func readResumed(ctx context.Context, store agentsession.Store, id string) (resumedRecord, error) {
	var (
		sess *agentsession.Session
		err  error
	)
	if r, ok := store.(agentsession.Reader); ok {
		sess, err = r.Read(ctx, id)
	} else {
		sess, err = store.Open(ctx, id)
	}
	if err != nil {
		return resumedRecord{}, fmt.Errorf("session %s: %w: %w", id, errUnread, err)
	}
	path := sess.Path(sess.Leaf())
	names, err := recordedNames(sess.Header(), path)
	return resumedRecord{
		names:  names,
		was:    ServersWorkspacesOf(sess.Header()),
		loaded: loadedIn(path),
	}, err
}

// finalNames is the final name of every server lists offer, in the order of
// the lists and, within one, of the declared names. config are the names of
// the servers the configs give, which keep theirs, and recorded the names a
// resumed session's header holds (nil for none).
//
// A recorded name wins, whether or not the clash it was made for is still
// there, and is kept for its server even while that server is not offered.
// An offered name that no config server has, and no server placed before it,
// is kept; any other becomes <name>-<label>. A labelled name that is taken,
// or that is no server's name, is an error. So is a name recorded in place
// of a declared one that a config server now has, or that a newly offered
// server declares. A server recorded under its declared name, which a config
// server now has, is named anew, and what was granted under the name is
// held back (movedNames).
func finalNames(config []string, lists []offeredList, recorded map[offeredKey]string) ([]offeredName, error) {
	configured := func(name string) (string, bool) {
		i := slices.IndexFunc(config, func(c string) bool { return collidesWithOffered(c, name) })
		if i < 0 {
			return "", false
		}
		return config[i], true
	}
	// origin names a list in a message; a recorded server's may be offered
	// by none of them now.
	origin := func(from string) string {
		if i := slices.IndexFunc(lists, func(l offeredList) bool { return l.from == from }); i >= 0 {
			return lists[i].by
		}
		if from == "" {
			return "the workspace"
		}
		return fmt.Sprintf("the servers workspace %q", from)
	}
	of := func(k offeredKey) string { return fmt.Sprintf("%s's server %s", origin(k.from), k.name) }

	// taken is whose each final name is; held, the recorded ones that are
	// not their server's declared name.
	taken, held := map[string]offeredKey{}, map[string]offeredKey{}
	keys := make([]offeredKey, 0, len(recorded))
	for k := range recorded {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareKeys)
	for _, k := range keys {
		final := recorded[k]
		if !workspace.ValidServerName(final) {
			return nil, fmt.Errorf("mcp: the session's record names %s %q, which is not a server's name", of(k), final)
		}
		if other, ok := taken[final]; ok {
			return nil, fmt.Errorf("mcp: the session's record names both %s and %s %s", of(other), of(k), final)
		}
		if c, ok := configured(final); ok {
			if final == k.name {
				continue
			}
			return nil, fmt.Errorf("mcp %s: the session recorded %s under this name, and your config's server %s has it now; rename yours", final, of(k), c)
		}
		taken[final] = k
		if final != k.name {
			held[final] = k
		}
	}

	var out []offeredName
	for _, l := range lists {
		names := slices.Clone(l.names)
		slices.Sort(names)
		for _, name := range names {
			k := offeredKey{l.from, name}
			if final, ok := recorded[k]; ok && taken[final] == k {
				out = append(out, offeredName{k, final})
				continue
			}
			if other, ok := held[name]; ok {
				return nil, fmt.Errorf("mcp %s: %s is newly offered, and the session recorded %s under this name; offer it under another", name, of(k), of(other))
			}
			final := name
			c, inConfig := configured(final)
			other, offered := taken[final]
			if inConfig || offered {
				first := "your config's server " + c
				if !inConfig {
					first = of(other)
				}
				label := l.from
				if label == "" {
					label = sessionLabel
				}
				final = name + "-" + label
				why := ""
				if o, ok := taken[final]; ok {
					why = of(o) + " has it"
				} else if c, ok := configured(final); ok {
					why = "your config's server " + c + " has it"
				} else if !workspace.ValidServerName(final) {
					why = "it is not a server's name (1 to 32 lowercase letters, digits and inner hyphens)"
				}
				if why != "" {
					return nil, fmt.Errorf("mcp %s: %s and %s have the name, and %s cannot be called %s, since %s; rename one", name, first, of(k), of(k), final, why)
				}
			}
			taken[final] = k
			out = append(out, offeredName{k, final})
		}
	}
	return out, nil
}

// serverNamesRecord is the header member of names, nil when there are none.
func serverNamesRecord(names []offeredName) json.RawMessage {
	if len(names) == 0 {
		return nil
	}
	raw, err := json.Marshal(asRecorded(names))
	if err != nil {
		return nil
	}
	return raw
}

// asRecorded is names as the record holds them.
func asRecorded(names []offeredName) []recordedName {
	rec := make([]recordedName, len(names))
	for i, n := range names {
		rec[i] = recordedName{From: n.from, Name: n.name, As: n.final}
	}
	return rec
}

// compareKeys orders offered servers by their origin, then their name.
func compareKeys(a, b offeredKey) int {
	return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.name, b.name))
}

// recordedNames are the final names a session records, those of its header
// h, or of the last entry on path that a resume wrote (changedNames); nil
// for a record with neither: a session offered no server, or one recorded
// before the names were kept.
func recordedNames(h agentsession.Header, path []agentsession.Entry) (map[offeredKey]string, error) {
	raw, _ := member(h, headerServerNames)
	for _, e := range path {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != contextNS {
			continue
		}
		var data map[string]json.RawMessage
		if json.Unmarshal(ce.Data, &data) != nil {
			continue
		}
		if next, ok := data[headerServerNames]; ok {
			raw = next
		}
	}
	if raw == nil {
		return nil, nil
	}
	var rec []recordedName
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("the session's record of its servers' names (%s): %w", headerServerNames, err)
	}
	out := make(map[offeredKey]string, len(rec))
	for _, r := range rec {
		for _, name := range []string{r.Name, r.As} {
			if !workspace.ValidServerName(name) {
				return nil, fmt.Errorf("the session's record of its servers' names (%s) holds %q, of the origin %q, which is not a server's name", headerServerNames, name, r.From)
			}
		}
		out[offeredKey{r.From, r.Name}] = r.As
	}
	return out, nil
}

// changedNames is the map a resume records when what it decided differs from
// recorded, and whether it does: recorded's, those of servers not offered now
// among them, with names'. A server recorded under its declared name, which a
// configured server now has, is left out: that name is the config's.
func changedNames(recorded map[offeredKey]string, names []offeredName, configured []MCPServer) ([]offeredName, bool) {
	all := maps.Clone(recorded)
	if all == nil {
		all = map[offeredKey]string{}
	}
	maps.DeleteFunc(all, func(k offeredKey, final string) bool {
		return final == k.name && slices.ContainsFunc(configured, func(m MCPServer) bool { return collidesWithOffered(m.Name, final) })
	})
	for _, n := range names {
		all[n.offeredKey] = n.final
	}
	if maps.Equal(all, recorded) {
		return nil, false
	}
	out := make([]offeredName, 0, len(all))
	for k, final := range all {
		out = append(out, offeredName{k, final})
	}
	slices.SortFunc(out, func(a, b offeredName) int { return compareKeys(a.offeredKey, b.offeredKey) })
	return out, true
}

// movedNames are the server names that mean another server now than in the
// record a session is resumed from, whose map is recorded and whose servers
// workspaces' were was: the final name of an offered server of names that the
// record does not show under it from the same origin, and a configured
// server's name that the record gave an offered one. A record with no map
// shows no offered server, and names a servers workspace's by its declared
// name. What was granted under such a name was another server's.
func movedNames(recorded map[offeredKey]string, was []ServersBeside, names []offeredName, configured []MCPServer) []string {
	var moved []string
	for _, n := range names {
		if recorded[n.offeredKey] != n.final {
			moved = append(moved, n.final)
		}
	}
	had := slices.Collect(maps.Values(recorded))
	if recorded == nil {
		for _, b := range was {
			had = append(had, b.Servers...)
		}
	}
	for _, m := range configured {
		if slices.Contains(had, m.Name) {
			moved = append(moved, m.Name)
		}
	}
	slices.Sort(moved)
	return slices.Compact(moved)
}

// recordServerNames writes names, the whole map, into the session's record,
// where the next resume reads it in place of the map before.
func (s *Session) recordServerNames(ctx context.Context, names []offeredName) {
	rec := s.Kit.Recorder()
	if rec == nil {
		return
	}
	if _, err := rec.Annotate(context.WithoutCancel(ctx), contextNS, map[string]any{headerServerNames: asRecorded(names)}); err != nil {
		fmt.Fprintf(warnings{}, "dax: recording the offered servers' names: %v\n", err)
	}
}
