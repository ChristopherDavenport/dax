package agent

// The trust a workspace's offered servers need (mcptrust.go). The far
// side chose the list: a served or tunnelled workspace's --servers, an
// executor's, or the file a directory over ssh declares them in, which the
// model's own bash can write. So a list is connected only once the user
// has trusted it, for this project, from that workspace and at the address
// dax reached it at: what the far side says of itself, its descriptor, any
// other address could say too. A box's units are not such a list: they are
// in the user's own config.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// trustedOffered is one offered list the user trusted: the project it was
// trusted for, by its workspace and the machine it is on, the workspace
// that offered it (From, "" for the project's own, else a servers
// workspace's name), the hash of the address dax reached that workspace at
// (addressOf, workspaceAddress; hashed, since a command line may hold what
// is private), and the list's hash (offeredHash). An entry with no
// address, or another, trusts nothing.
type trustedOffered struct {
	Workspace recordedWorkspace `json:"workspace"`
	From      string            `json:"from"`
	Address   string            `json:"address_sha256,omitempty"`
	Servers   string            `json:"servers_sha256"`
}

// sessionAddress identifies the address dax reached the session's workspace
// ws at: an executor's command, URL or ssh target, as the header marks it,
// which is "" for one reached over a transport the program made
// (ConnectExecutor); else ws's own (workspaceAddress).
func (o Options) sessionAddress(ws workspace.Workspace) string {
	if o.Executor != nil {
		return o.Executor.addr
	}
	return workspaceAddress(ws.Descriptor())
}

// workspaceAddress identifies the address of a workspace that is no
// executor's by the kind and ref of its descriptor d: a served or
// tunnelled workspace's client writes them from the URL or the hub name it
// was given, not from what the far side says.
func workspaceAddress(d workspace.Descriptor) string {
	return addressID(struct {
		Kind string `json:"kind"`
		Ref  string `json:"ref"`
	}{d.Kind, d.Ref})
}

// digester is a workspace that says the digest of the declaration of the
// servers it offers, their commands included (connect.Remote).
type digester interface{ ServersDigest() string }

// offeredHash identifies the list sp offers: "decl:" and the digest of its
// declaration when sp says one, which changes with a server's command, and
// otherwise "list:" and the hash of what it lists, each server's name,
// description and whether it has secrets. One kind never equals the other.
func offeredHash(sp workspace.ServerProvider, list []MCPServer) string {
	if d, ok := sp.(digester); ok {
		if digest := d.ServersDigest(); digest != "" {
			return "decl:" + digest
		}
	}
	type canon struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Secrets     bool   `json:"secrets"`
	}
	set := make([]canon, len(list))
	for i, m := range list {
		set[i] = canon{m.declared, m.Description, m.offeredSecrets}
	}
	slices.SortFunc(set, func(a, b canon) int { return strings.Compare(a.Name, b.Name) })
	b, _ := json.Marshal(set)
	sum := sha256.Sum256(b)
	return "list:" + hex.EncodeToString(sum[:])
}

// boxUnit says whether the server called name, offered by the session's own
// workspace, is a unit of a box of o's: one the user's own box config
// names, which needs no trust. That is a box's place, a server this program
// serves itself, or a box host, the command the user's config gives
// (--box). What any other executor says of itself, that it is a box host
// included, is the far side's word.
func (o Options) boxUnit(name string) bool {
	switch ex := o.Executor; {
	case ex == nil:
		return false
	case ex.trustPlace:
		return true
	case ex.boxHost:
		return slices.Contains(boxUnits(ex.r.Box()), name)
	}
	return false
}

// offeredAdmission is what trust makes of the offered lists.
type offeredAdmission struct {
	// lists are those given, each with the servers the session connects.
	lists []workspaceServers
	// left are those given whose list is not trusted, each with the
	// servers left out of it.
	left []workspaceServers
	// now are the lists --trust-mcp trusts at this start, and trusting
	// those same, each with the servers it trusts, in now's order.
	now      []trustedOffered
	trusting []workspaceServers
}

// admitOffered is what o trusts of lists, for the project in d: a box's
// units; all of a list --trust-mcp trusts now, that this program trusted
// so before, or that file holds; and nothing else of one. Nothing is said
// or recorded here. err is a trust file that could not be read, which
// trusts nothing.
func admitOffered(o Options, d workspace.Descriptor, lists []workspaceServers) (a offeredAdmission, err error) {
	key := recordedWorkspace{Kind: d.Kind, Ref: d.Ref, Root: d.Root, Host: d.Host}
	var kept mcpTrustFile
	if file := o.trustFile(); file != "" {
		kept, err = readTrust(file)
	}
	for _, l := range lists {
		var units, others []MCPServer
		for _, m := range l.servers {
			if l.from == "" && o.boxUnit(m.declared) {
				units = append(units, m)
			} else {
				others = append(others, m)
			}
		}
		entry := trustedOffered{Workspace: key, From: l.from, Address: l.address, Servers: l.hash}
		switch {
		case len(others) == 0:
		case o.TrustMCP && !o.offeredSpent:
			trusting := l
			trusting.servers = others
			a.now, a.trusting = append(a.now, entry), append(a.trusting, trusting)
		case slices.Contains(o.offeredTrust, entry), entry.Address != "" && slices.Contains(kept.Offered, entry):
		default:
			out := l
			out.servers = others
			a.left = append(a.left, out)
			l.servers = units
		}
		a.lists = append(a.lists, l)
	}
	return a, err
}

// trustOffered is admitOffered, with what it left out said, what
// --trust-mcp trusts at this start said, a line each list, and recorded, and
// a trust file that cannot be read said through said.
func trustOffered(o Options, d workspace.Descriptor, lists []workspaceServers, said *unreadTrust) offeredAdmission {
	a, err := admitOffered(o, d, lists)
	if err != nil {
		said.say(err)
	}
	for _, l := range a.left {
		fmt.Fprintf(warnings{}, "dax: %s\n", leftOut(l, d))
	}
	file := o.trustFile()
	for i, l := range a.trusting {
		keep := "for " + where(d)
		if file == "" || a.now[i].Address == "" {
			keep = "for this session"
		}
		fmt.Fprintf(warnings{}, "dax: --trust-mcp trusts the MCP servers %s offers (%s) %s\n", l.by, serverNames(l.servers), keep)
	}
	if file != "" && len(a.now) > 0 {
		if err := recordOffered(file, a.now, said); err != nil {
			fmt.Fprintf(warnings{}, "dax: the offered MCP servers are trusted for this session, but the trust could not be kept: %v\n", err)
		}
	}
	return a
}

// recordOffered keeps each of entries in file as the list trusted for its
// project and workspace, in place of any before. One with no address would
// trust nothing, and is not kept.
func recordOffered(file string, entries []trustedOffered, said *unreadTrust) error {
	entries = slices.DeleteFunc(slices.Clone(entries), func(e trustedOffered) bool { return e.Address == "" })
	if len(entries) == 0 {
		return nil
	}
	return updateTrust(file, said, func(t *mcpTrustFile) {
		for _, e := range entries {
			t.Offered = slices.DeleteFunc(t.Offered, func(o trustedOffered) bool { return o.Workspace == e.Workspace && o.From == e.From })
			t.Offered = append(t.Offered, e)
		}
	})
}

// leftOut is the line that says l's servers are not started in the project
// in d, and how to trust them.
func leftOut(l workspaceServers, d workspace.Descriptor) string {
	list := serverNames(l.servers)
	switch {
	case l.from != "":
		return fmt.Sprintf("not starting the MCP servers %s offers (%s), since you have not trusted this list for %s; they run there; run with --trust-mcp to start them", l.by, list, where(d))
	case config.IsSSHRef(d.Ref):
		return fmt.Sprintf("not starting the MCP servers %s declares in its ~/.config/workspace-mcp/servers.json (%s), since you have not trusted this list; they run on that machine; read them there and run with --trust-mcp to start them", where(d), list)
	}
	return fmt.Sprintf("not starting the MCP servers the workspace %s offers (%s), since you have not trusted this list; they run there; run with --trust-mcp to start them", where(d), list)
}

// serverNames are the declared names of servers, sorted, for a line: each a
// server's name (offeredServers refuses one that is not).
func serverNames(servers []MCPServer) string {
	names := make([]string, len(servers))
	for i, m := range servers {
		names[i] = m.declared
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}
