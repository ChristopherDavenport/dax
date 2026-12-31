package agent

// Which MCP server a saved grant was given to. A rule names a server's
// tools by the server's name alone (mcp__<name>__<tool>), and another
// server may have that name later: another project's config, --mcp's
// next command, one /mcp add starts, one a workspace offers. So a grant
// kept for the project records the server it was given to, and is in
// force only while the server that has the name is that one.

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentpolicy"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// The origins of an MCP server: who declares it (grantServer.Origin).
const (
	originUser    = "user"    // the user's config
	originProject = "project" // the project's config
	originFlag    = "flag"    // --mcp
	originAdd     = "add"     // /mcp add
	originEditor  = "editor"  // an editor over ACP
	originOffered = "offered" // a workspace
	originBox     = "box"     // a box's units
	// originWorkspace ends with the session: its grants are never kept.
	originWorkspace = "workspace"
)

// grantServer is an MCP server as a saved grant records it: who declares
// it and what is known of it. Two are one server when they are equal.
// What may hold something private, a command line, a URL or an address,
// is kept hashed only.
type grantServer struct {
	Origin string `json:"origin"`
	// Name is the name its declarer knows it by.
	Name string `json:"name"`
	// From is, of an offered server, the servers workspace's name, "" for
	// the session's own workspace.
	From string `json:"from,omitempty"`
	// Address is, of an offered server, the hash of the address dax
	// reached its workspace at, as the trust file has it (offeredtrust.go).
	Address string `json:"address_sha256,omitempty"`
	// URL is, of a server of the user's config, the hash of its URL, when
	// it has one. Its command is left out, so a new version of the server
	// keeps its grants: the user's own config is theirs to change.
	URL string `json:"url_sha256,omitempty"`
	// Declaration is, of a server of the project's config, --mcp, /mcp add
	// or an editor, the hash of its command, URL and placement ("in").
	Declaration string `json:"declaration_sha256,omitempty"`
	// Place is a made workspace's: the next of its name is another server.
	Place string `json:"place,omitempty"`
}

// declaredServer is the identity of a server m that a config, the command
// line, /mcp add or an editor declares.
func declaredServer(m MCPServer) grantServer {
	origin := m.origin
	switch {
	case origin != "":
	case m.Flag:
		origin = originFlag
	case m.Project:
		origin = originProject
	default:
		origin = originUser
	}
	id := grantServer{Origin: origin, Name: m.Name}
	url := ""
	if m.URL != "" {
		url = normalURL(m.URL)
	}
	if origin == originUser {
		if url != "" {
			id.URL = addressID(url)
		}
		return id
	}
	in := ""
	if m.Host {
		in = config.MCPInHost
	}
	id.Declaration = addressID(struct {
		Command string `json:"command"`
		URL     string `json:"url"`
		In      string `json:"in"`
	}{m.Command, url, in})
	return id
}

// offeredIdentity is the identity of the server the list l offers under
// the declared name: a box's unit, or one a workspace offers at l's
// address. It is nil for one that cannot be identified, offered over a
// transport the program made, which has no address (one with no Workspace.Address).
func offeredIdentity(o Options, l workspaceServers, declared string) *grantServer {
	switch {
	case l.from == "" && o.boxUnits():
		return &grantServer{Origin: originBox, Name: declared}
	case l.address == "":
		return nil
	}
	return &grantServer{Origin: originOffered, Name: declared, From: l.from, Address: l.address}
}

// identity is m as a saved grant records it, nil for a server that cannot
// be identified, whose tools are granted for the session alone.
func (m MCPServer) identity() *grantServer {
	if m.offeredBy != nil {
		return m.offeredID
	}
	id := declaredServer(m)
	return &id
}

// serverIDs is which server each MCP server connected is, by the name its
// tools are under: what a grant of one of them is bound to. It is nil for a
// server that cannot be identified. Nothing else is locked while its lock is
// held, so a caller may hold any.
type serverIDs struct {
	mu     sync.Mutex
	byName map[string]*grantServer
}

// set keeps which server has name now.
func (ids *serverIDs) set(name string, id *grantServer) {
	ids.mu.Lock()
	defer ids.mu.Unlock()
	if ids.byName == nil {
		ids.byName = map[string]*grantServer{}
	}
	ids.byName[name] = id
}

// remove forgets the server called name.
func (ids *serverIDs) remove(name string) {
	ids.mu.Lock()
	defer ids.mu.Unlock()
	delete(ids.byName, name)
}

// all is which server each name is of now, a copy.
func (ids *serverIDs) all() map[string]*grantServer {
	ids.mu.Lock()
	defer ids.mu.Unlock()
	return maps.Clone(ids.byName)
}

// setMCPIdentity keeps which server has name now, once it is one the
// session connects.
func (s *Session) setMCPIdentity(name string, id *grantServer) { s.mcpIDs.set(name, id) }

// serverState is what the session knows of the server whose tools a rule
// names.
type serverState int

const (
	// ruleOfNoServer is a rule that can name no MCP server's tool.
	ruleOfNoServer serverState = iota
	// serverAbsent: no server of the session's identities has the name,
	// or the rule is no one server's (mcp__*).
	serverAbsent
	// serverUnidentified: the server with the name cannot be identified.
	serverUnidentified
	// serverIdentified: server says which one has the name.
	serverIdentified
)

// ruleOwner is whose tools a rule names, as the session's servers are
// now. Two are equal when the rule means the same thing.
type ruleOwner struct {
	state  serverState
	server grantServer // of serverIdentified alone
}

// identity is the server a grant is kept for, nil for none dax can name.
func (o ruleOwner) identity() *grantServer {
	if o.state != serverIdentified {
		return nil
	}
	return &o.server
}

// ruleServer is whose tools rule names now.
func (s *Session) ruleServer(rule string) ruleOwner { return s.mcpIDs.owner(rule) }

// owner is whose tools rule names now.
func (ids *serverIDs) owner(rule string) ruleOwner {
	if !namesMCPTool(rule) {
		return ruleOwner{state: ruleOfNoServer}
	}
	name, ok := serverOfRule(rule)
	if !ok {
		return ruleOwner{state: serverAbsent}
	}
	ids.mu.Lock()
	defer ids.mu.Unlock()
	switch id, has := ids.byName[name]; {
	case !has:
		return ruleOwner{state: serverAbsent}
	case id == nil:
		return ruleOwner{state: serverUnidentified}
	default:
		return ruleOwner{state: serverIdentified, server: *id}
	}
}

// namesMCPTool says whether rule can name a tool of an MCP server: a name
// under mcp__, or a glob such a name can match.
func namesMCPTool(rule string) bool {
	parsed, err := agentpolicy.ParseRules(rule)
	return err == nil && slices.ContainsFunc(parsed, func(r agentpolicy.Rule) bool {
		lit, _, glob := strings.Cut(r.Tool, "*")
		return strings.HasPrefix(lit, "mcp__") || glob && strings.HasPrefix("mcp__", lit)
	})
}

// serverOfRule is the one server whose tools rule names, as
// mcp__<server>__<tool> or mcp__<server>__*.
func serverOfRule(rule string) (string, bool) {
	parsed, err := agentpolicy.ParseRules(rule)
	if err != nil || len(parsed) != 1 {
		return "", false
	}
	return serverOfTool(parsed[0].Tool)
}
