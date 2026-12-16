package boxplace

// This file is a box's project: its directory, its name, the program a box
// mounts, and what may not be mounted.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// NameFor is the box name of the project in dir: dax-, the directory's
// base as a container name may spell it, and the first eight hex digits
// of the SHA-256 of dir, so two projects with one base differ.
func NameFor(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	base := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '-'
	}, filepath.Base(dir))
	if len(base) > 32 {
		base = base[:32]
	}
	base = strings.Trim(base, "-._")
	if base == "" {
		base = "root"
	}
	return "dax-" + base + "-" + hex.EncodeToString(sum[:4])
}

// ProjectDir is dir as boxes name it: absolute with its links
// resolved, so a project reached through a link is one box.
func ProjectDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// Self is this program's executable with its links resolved, the dax
// a box mounts.
func Self() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// CheckMounts refuses mounts that would defeat the box or that docker would
// misread: a project dir at the root, at home or above it, whose mount would
// hand the tools every key and config there (dax's own among them), and a
// path of the project or of binary with a colon, where docker's -v splits.
func CheckMounts(dir, binary, home string) error {
	for _, p := range []string{dir, binary} {
		if strings.Contains(p, ":") {
			return fmt.Errorf("box: %s: a path with a colon cannot be mounted", p)
		}
	}
	clean := filepath.Clean(dir)
	if clean == "/" || (home != "" && (clean == home || strings.HasPrefix(home, clean+"/"))) {
		return fmt.Errorf("box: %s holds your home directory, which the box would mount with every key and config in it; start dax in the project's directory", dir)
	}
	return nil
}
