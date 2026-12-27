package agent

// A URL question (agenttool.Elicitation.URL: MCP's URL mode, a sign-in or a
// payment) is for the person and never for a model, and the elicitor puts it
// to the fronts answering. Only an MCP server the person set up may ask one
// (personsServer): not a made workspace's or the executor's, where the model's
// own commands run. It is no permission: no policy rule, mode or grant answers
// it, and it grants nothing. A yes says the person will open the page
// themselves; dax never opens or fetches it.

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/internal/askedby"
	"github.com/ChristopherDavenport/dax/internal/heldtask"
)

// maxPageMessage bounds a server's words in a URL question, in runes.
const maxPageMessage = 500

// maxPageAddress and maxPageHost bound an address and its host, in bytes. A
// host's end says whose it is, and the terminal client shows three rows.
const (
	maxPageAddress = 4096
	maxPageHost    = 80
)

// askPage is elicit for a URL question. The person is shown who asks, the
// host, the server's message as its own words and, by the front, the whole
// address. It is cancelled by policy, with a line to the person, when the
// asking tool is not a server's they set up (none known among them), when the
// address is odd (oddAddress), when nobody can be asked (-p, or no front
// answering), and for an A2A caller's conversation, whose user is not ours to
// send to a page. A held task's waits for somebody, as its permission does.
func (s *Session) askPage(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
	nobody := agenttool.Answer{Action: agenttool.ActionCancel, By: agenttool.ByPolicy}
	from := askedby.From(ctx)
	who := pageAsker(from)
	said := clipRunes(view.CleanLine(q.Message), maxPageMessage)
	if !s.personsServer(from.Tool) {
		s.opts.log("[%s asks you to open a page, which dax puts to you only for a server you set up; cancelled: %s]", who, said)
		return nobody, nil
	}
	if why := oddAddress(q.URL); why != "" {
		s.opts.log("[%s asks you to open a page at an address dax does not show (%s); cancelled: %s]", who, why, said)
		return nobody, nil
	}
	if _, caller := callerOf(ctx); !caller && !s.opts.OneShot {
		u, _ := url.Parse(q.URL) // parsed by oddAddress
		q.Message = fmt.Sprintf("%s asks you to open a page on %s. dax opens nothing: yes means you will open it yourself, no declines. Its message: %q", who, u.Host, said)
		_, task := agentturn.TaskQuestionFrom(ctx)
		ans, gone, err := s.askWaiting(ctx, q, task || heldtask.Is(ctx))
		switch {
		case gone != nil:
			return agenttool.Answer{}, gone
		case err == nil:
			return ans, nil
		case ctx.Err() != nil:
			// The call or the task ended while somebody was asked.
			return nobody, nil
		}
	}
	s.opts.log("[%s asks you to open a page; nobody can be asked, cancelled: %s]", who, said)
	return nobody, nil
}

// personsServer reports whether the tool called name is of an MCP server the
// person set up: the config's, /mcp add's, an editor's or one a workspace
// offers. A made workspace's is not, nor the executor's tools or an
// extension's own server, which Info does not list as theirs.
func (s *Session) personsServer(tool string) bool {
	server, ok := serverOfTool(tool)
	return ok && slices.ContainsFunc(s.serverList(), func(m MCPServerInfo) bool {
		return m.Name == server && m.Placement != PlacedMade
	})
}

// pageAsker names who asks for a page: the MCP server of the tool, and the
// created peer whose call it is.
func pageAsker(from askedby.Source) string {
	who := "a tool"
	if server, ok := serverOfTool(from.Tool); ok {
		who = "the MCP server " + view.CleanLine(server)
	} else if from.Tool != "" {
		who = "the tool " + view.CleanLine(from.Tool)
	}
	if from.Peer != "" {
		who = "in the agent " + view.CleanLine(from.Peer) + ", " + who
	}
	return who
}

// oddAddress says why dax shows nobody the page at address, "" when it
// shows it: an address that is not what it looks like is refused.
func oddAddress(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		u = &url.URL{}
	}
	host := strings.ToLower(u.Hostname())
	ip, err := netip.ParseAddr(host)
	isIP := err == nil && ip.Zone() == ""
	labels := strings.Split(strings.TrimRight(host, "."), ".")
	last := labels[len(labels)-1]
	switch {
	// Format characters (a bidi override, a zero-width space) and spaces
	// would have the person read another address than the one given.
	case strings.ContainsFunc(address, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) }):
		return "it holds a space or a character that does not show"
	case len(address) > maxPageAddress:
		return fmt.Sprintf("it is over %d bytes", maxPageAddress)
	case u.Scheme != "http" && u.Scheme != "https" || host == "":
		return "it is no http or https address"
	case u.User != nil:
		return "it has a user part before the host"
	case len(host) > maxPageHost:
		return fmt.Sprintf("its host is over %d bytes", maxPageHost)
	case isIP:
		return ""
	case strings.ContainsFunc(host, func(r rune) bool { return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789-_.", r) }):
		return "its host holds a character no host name has"
	// A browser reads 2130706433, 0x7f.1 and 127.1 as 127.0.0.1.
	case strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x"):
		return "its host is a number a browser reads as another address"
	case slices.ContainsFunc(labels, func(l string) bool { return strings.HasPrefix(l, "xn--") }):
		return "its host is in punycode"
	}
	return ""
}
