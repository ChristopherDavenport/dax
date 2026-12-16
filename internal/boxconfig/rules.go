// Package boxconfig is the box host config: the units, each an envelope of
// files, connectivity and secrets, the profiles a session asks for, and what a
// session may ask of them, which only ever narrows. It is the standard
// library alone, so dax's config can read it without the maker or docker.
package boxconfig

import "strings"

// The modes of a box's internet.
const (
	// InternetOff refuses every request: the box has no internet.
	InternetOff = "off"
	// InternetAllow takes requests to the hosts Rules.Allow names.
	InternetAllow = "allow"
	// InternetOn takes requests to any host.
	InternetOn = "on"
)

// Rules are what a box's internet is held to. Whatever the mode, a
// destination that is this machine, a private network, a link-local
// address (a cloud's metadata service among them) or not a public
// unicast address is refused, and only ports 80 and 443 are reached.
type Rules struct {
	Internet string `json:"internet"`
	// Allow, in mode allow, are the hosts taken: a host name, or *.domain
	// for every name below domain (not domain itself).
	Allow []string `json:"allow,omitempty"`
}

// Allows reports whether r takes host, a name or an address, lower case.
func (r Rules) Allows(host string) bool {
	switch r.Internet {
	case InternetOn:
		return true
	case InternetAllow:
		for _, a := range r.Allow {
			a = strings.ToLower(a)
			if d, ok := strings.CutPrefix(a, "*."); ok {
				if strings.HasSuffix(host, "."+d) {
					return true
				}
			} else if host == a {
				return true
			}
		}
	}
	return false
}

// Same reports whether r and o take the same requests.
func (r Rules) Same(o Rules) bool {
	if r.Internet != o.Internet {
		return false
	}
	if r.Internet != InternetAllow {
		return true
	}
	return strings.Join(r.Allow, "\n") == strings.Join(o.Allow, "\n")
}

// String is r as a status line names it: off, on, or allow and its
// hosts.
func (r Rules) String() string {
	if r.Internet == InternetAllow {
		return "allow " + strings.Join(r.Allow, ",")
	}
	return r.Internet
}
