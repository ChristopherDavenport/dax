package boxplace

// This file is what is said of a persistent place another dax made. The
// place keeps that dax mounted as its offering, so after an upgrade, or with
// an older binary than the one that made it, this dax may not be able to
// serve it.

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
)

// FoundPlace is what was learned of the persistent place a make took rather
// than made: the version of the program in it, when it is not this one's. It
// is Options.Found, and Explain reads it once the make has failed. The zero
// value knows nothing, and so does nil.
type FoundPlace struct {
	mu                            sync.Mutex
	name, id, instance, otherThan string // otherThan is the other version
	mode                          agentworkspace.MakeMode
}

func (f *FoundPlace) set(name, id, instance, version string, mode agentworkspace.MakeMode) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.name, f.id, f.instance, f.otherThan, f.mode = name, id, instance, version, mode
}

// Explain is err, the failure of a session's make. When the make took a
// running persistent place whose program is another version than this one,
// it says what to do about that place, with err after it; otherwise it is
// err. A version that differs refuses nothing by itself, since most
// upgrades change no tool and the place goes on working.
func (f *FoundPlace) Explain(err error) error {
	if f == nil || err == nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.otherThan == "" {
		return err
	}
	return anotherDax(f.name, f.id, f.instance, f.otherThan, f.mode, err)
}

// anotherDax is the error of the persistent place id, whose program is
// another name (this program's) than this one: its version, "" for one too
// old to say, its container instance, the mode this session asked for, and
// cause, nil for none. It says how to reach the place with the program that
// made it, which is often gone from this machine but is in the container:
// the running container still sees the file it mounted, where docker cp
// would copy the file now at that mount's host path, which an upgrade has
// replaced. That program reads the config strictly and refuses a field it
// does not know, so it is given a file of its own with --config, and there
// is no flag for a persistent lifetime, so the file names it: box.lifetime
// and box.mode are all it holds.
func anotherDax(name, id, instance, version string, mode agentworkspace.MakeMode, cause error) error {
	by := "an older " + name
	if version != "" {
		by = name + " " + version
	}
	if instance == "" {
		instance = "<the place's container>"
	}
	if mode == "" {
		mode = agentworkspace.ModeClone
	}
	advice := fmt.Sprintf("box: the persistent place %s was made by %s, whose tools are not this one's. To keep its work, copy that %s out with `docker exec %s cat %s > <file> && chmod +x <file>`, write a config file holding only {\"box\":{\"lifetime\":\"persistent\",\"mode\":%q}}, run `<file> --config <that file> --box` in this directory, then /return or /abandon the place there. Nothing in the place was changed. If that fails, see docs/sandbox.md.",
		id, by, name, instance, OfferPath, mode)
	if cause == nil {
		return fmt.Errorf("%s", advice)
	}
	return fmt.Errorf("%s The cause: %w", advice, cause)
}

// versionWord is a version as a program in a place may name it: it is printed
// to a terminal, and the place is where the model runs.
var versionWord = regexp.MustCompile(`^[A-Za-z0-9._+()-]{1,80}$`)

// offeredVersion is the version in out, what "workspace-mcp version" run in
// a place answered ("<name> workspace-mcp <version>"), and whether out names
// one at all.
func offeredVersion(out []byte) (string, bool) {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	_, v, ok := strings.Cut(strings.TrimSpace(lines[len(lines)-1]), " "+Word+" ")
	return v, ok
}
