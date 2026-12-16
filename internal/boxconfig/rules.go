// Package boxconfig is the box host config: the units, each an envelope of
// files, connectivity and secrets, the profiles a session asks for, and what a
// session may ask of them, which only ever narrows. It is the standard
// library alone, so dax's config can read it without the maker or docker.
package boxconfig

// The modes of a box's internet.
const (
	// InternetOff refuses every request: the box has no internet.
	InternetOff = "off"
	// InternetAllow takes requests to the hosts Rules.Allow names.
	InternetAllow = "allow"
	// InternetOn takes requests to any host.
	InternetOn = "on"
)

// Rules are what a box's internet is held to.
type Rules struct {
	Internet string
	// Allow, in mode allow, are the hosts taken: a host name, or *.domain
	// for every name below domain (not domain itself).
	Allow []string
}
