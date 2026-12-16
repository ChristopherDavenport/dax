package agent

// The trust MCP servers need before they start, when their list is not
// the user's own: a repository's config may name servers, which run
// commands or reach URLs the repository chose, and a workspace may offer
// servers of its own, which whoever is on the far side chose. A list of
// either kind starts only once the user has trusted that exact list
// (--trust-mcp), recorded here.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/internal/private"
)

// DefaultMCPTrustFile is where the projects whose MCP servers the user
// trusted are kept: mcp-trust.json in dir, the user's dax directory.
func DefaultMCPTrustFile(dir string) string { return filepath.Join(dir, "mcp-trust.json") }

// mcpTrustFile is the trust file's contents: one entry per project, the
// set of its config's servers the user last trusted for it, and one per
// project and offering workspace, the list it offered that the user last
// trusted. A dax from before offered lists needed trust rewrites the file
// without Offered when it records a project's trust.
type mcpTrustFile struct {
	Projects []trustedProject `json:"projects"`
	Offered  []trustedOffered `json:"offered,omitempty"`
}

// trustedProject is a project, by its workspace (its identity, as dax sessions list
// has it), and the hash of the server set trusted for it.
type trustedProject struct {
	Workspace recordedWorkspace `json:"workspace"`
	Servers   string            `json:"servers_sha256"`
}

// serverSetHash is the SHA-256 of servers' canonical JSON: each server's
// name, command, URL and placement, in name order. A change to any of
// them is another set. here says the workspace cannot start a process,
// so a command placed in it would run on this machine: that is a
// placement of its own, so a set trusted while it ran in the workspace
// is not trusted to run here. (A workspace that can start one leaves
// the hash as it was before here was kept.)
func serverSetHash(servers []MCPServer, here bool) string {
	type canon struct {
		Name    string `json:"name"`
		Command string `json:"command,omitempty"`
		URL     string `json:"url,omitempty"`
		Host    bool   `json:"host,omitempty"`
		Here    bool   `json:"here,omitempty"`
	}
	set := make([]canon, 0, len(servers))
	for _, m := range servers {
		set = append(set, canon{m.Name, m.Command, m.URL, m.Host, here && m.URL == "" && !m.Host})
	}
	slices.SortFunc(set, func(a, b canon) int { return strings.Compare(a.Name, b.Name) })
	b, _ := json.Marshal(set)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// trusted is servers less the project's, unless the user trusts the
// project's set for the project in d, placed as here says
// (serverSetHash): given trust, the set is recorded as the project's in
// file; otherwise it must be the set file holds for the project. What
// is left out is said once, with how to trust it.
// trustFile is where o's trusted sets are kept, "" for none
// (NoMCPTrustFile).
func (o Options) trustFile() string {
	switch {
	case o.NoMCPTrustFile:
		return ""
	case o.MCPTrustFile != "":
		return o.MCPTrustFile
	}
	return DefaultMCPTrustFile(DefaultUserDir())
}

// said is the opening's, so a file that cannot be read is said once.
//
// file "" is no trust file: nothing is read or recorded, and only
// trust starts the project's servers. Over ssh the project is another
// machine's, and the lines, that of a set left out and that of one being
// trusted, name its servers that are this machine's all the same: those
// placed on the host and those at a URL.
func trusted(servers []MCPServer, d workspace.Descriptor, here bool, file string, trust bool, said ...*unreadTrust) []MCPServer {
	var unread *unreadTrust
	if len(said) > 0 {
		unread = said[0]
	}
	mine, project := splitProject(servers)
	if len(project) == 0 {
		return servers
	}
	key := recordedWorkspace{Kind: d.Kind, Ref: d.Ref, Root: d.Root}
	h := serverSetHash(project, here)
	var ours []string
	if config.IsSSHRef(d.Ref) {
		for _, m := range project {
			if m.Host || m.URL != "" {
				ours = append(ours, m.Name)
			}
		}
	}
	if trust && len(ours) > 0 {
		fmt.Fprintf(warnings{}, "dax: of the MCP servers the config of %s names, %s run on, or are called from, this machine, not that one\n", where(d), strings.Join(ours, ", "))
	}
	if trust && file == "" {
		return servers
	}
	if trust {
		if err := recordTrust(file, key, h, unread); err != nil {
			fmt.Fprintf(warnings{}, "dax: the project's MCP servers are trusted for this session, but the trust could not be kept: %v\n", err)
		}
		return servers
	}
	var t mcpTrustFile
	if file != "" {
		var err error
		if t, err = readTrust(file); err != nil {
			unread.say(err)
		}
	}
	if slices.Contains(t.Projects, trustedProject{Workspace: key, Servers: h}) {
		return servers
	}
	names := make([]string, len(project))
	for i, m := range project {
		names[i] = m.Name
	}
	also := ""
	if len(ours) > 0 {
		also = fmt.Sprintf(" (%s would run on, or be called from, this machine)", strings.Join(ours, ", "))
	}
	fmt.Fprintf(warnings{}, "dax: not starting the MCP servers this project's config names (%s), since you have not trusted this set for %s; read them in its .dax/config.json and run with --trust-mcp to start them%s\n", strings.Join(names, ", "), where(d), also)
	return mine
}

// startedServers is what trusted gives of servers, with nothing said or
// recorded.
func startedServers(servers []MCPServer, d workspace.Descriptor, here bool, file string, trust bool) []MCPServer {
	mine, project := splitProject(servers)
	if len(project) == 0 || trust {
		return servers
	}
	if file != "" {
		key := recordedWorkspace{Kind: d.Kind, Ref: d.Ref, Root: d.Root}
		if t, err := readTrust(file); err == nil && slices.Contains(t.Projects, trustedProject{Workspace: key, Servers: serverSetHash(project, here)}) {
			return servers
		}
	}
	return mine
}

// splitProject is servers as the user's and the project's.
func splitProject(servers []MCPServer) (mine, project []MCPServer) {
	for _, m := range servers {
		if m.Project {
			project = append(project, m)
		} else {
			mine = append(mine, m)
		}
	}
	return mine, project
}

// readTrust is file's contents; a missing file trusts nothing, and so
// does one another account could have written (checkPrivate).
func readTrust(file string) (mcpTrustFile, error) {
	var t mcpTrustFile
	if err := checkPrivate(file); err != nil {
		return t, fmt.Errorf("the MCP trust file %s: %w; trusting nothing in it", file, err)
	}
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return t, fmt.Errorf("the MCP trust file: %w", err)
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return mcpTrustFile{}, fmt.Errorf("the MCP trust file %s: %w; trusting nothing in it", file, err)
	}
	return t, nil
}

// unreadTrust says, once in an opening, that the trust file cannot be read,
// however many read it. A nil one says it each time.
type unreadTrust struct{ said bool }

func (u *unreadTrust) say(err error) {
	if u != nil {
		if u.said {
			return
		}
		u.said = true
	}
	fmt.Fprintf(warnings{}, "dax: %v\n", err)
}

// recordTrust keeps h as the set trusted for the project key in file,
// in place of any set before.
func recordTrust(file string, key recordedWorkspace, h string, said *unreadTrust) error {
	return updateTrust(file, said, func(t *mcpTrustFile) {
		t.Projects = slices.DeleteFunc(t.Projects, func(p trustedProject) bool { return p.Workspace == key })
		t.Projects = append(t.Projects, trustedProject{Workspace: key, Servers: h})
	})
}

// updateTrust rewrites file as edit leaves its contents, in a private
// directory, the file replaced whole. One that cannot be read is written
// anew, which is said.
func updateTrust(file string, said *unreadTrust, edit func(*mcpTrustFile)) error {
	if err := private.SecureDir(filepath.Dir(file)); err != nil {
		return err
	}
	// A file that cannot be trusted is replaced by one that holds this
	// trust alone: what it held was untrusted anyway.
	t, err := readTrust(file)
	if err != nil {
		said.say(err)
		fmt.Fprintf(warnings{}, "dax: the MCP trust file %s is written anew, and the trust it held is gone\n", file)
		t = mcpTrustFile{}
	}
	edit(&t)
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".mcp-trust-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// checkPrivate refuses a trust file another account could have written:
// one whose directory or itself is writable by group or others, or that
// is not this user's. A missing file is no refusal: it trusts nothing.
func checkPrivate(file string) error {
	for _, p := range []string{filepath.Dir(file), file} {
		fi, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s is writable by other users (mode %04o)", p, fi.Mode().Perm())
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
			return fmt.Errorf("%s belongs to another user", p)
		}
	}
	return nil
}
