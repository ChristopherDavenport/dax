package boxconfig

// This file is what a box host config's file must be. A box writes its
// project, so a config there is refused wherever a box is made, started or
// attached from it: it could give itself images, mounts or an env: value for
// the next session. And one that declares a secret says what this machine
// reads and where it is sent, one that allows groups opens one place to
// another, and fetch_allow a host to what a fetch runs, so each is the user's own or root's, and not writable by others.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// own says what in h only a file no one else can write may say: a unit's secret, of
// any source, fetch_allow, which opens a host to what a fetch runs, and groups. "" is nothing.
func (h HostConfig) own() string {
	for _, u := range h.Units {
		if len(u.Secrets) > 0 {
			return "declares a secret"
		}
	}
	switch {
	case len(h.FetchAllow) > 0:
		return "sets fetch_allow"
	case h.Groups:
		return "allows groups"
	}
	return ""
}

// CheckOutside refuses a config read from a file that lies in project, where a
// box may rewrite it, whatever it declares: the path it was named by, each
// link on the way and the file they end at, as they are and with their
// directories' links followed. A config read from no file, and an empty
// project, pass. What makes, starts or attaches a box calls it; a command that
// only looks at one or ends it does not.
func (h HostConfig) CheckOutside(project string) error {
	if h.path == "" || project == "" {
		return nil
	}
	dir, err := filepath.Abs(project)
	if err != nil {
		return fmt.Errorf("box host config %s: %w", h.path, err)
	}
	followed := resolvedPath(dir)
	// The paths are those the load went through, not ones resolved again.
	for _, p := range h.through {
		beside := filepath.Join(resolvedPath(filepath.Dir(p)), filepath.Base(p))
		if liesIn(p, dir) || liesIn(p, followed) || liesIn(beside, followed) {
			return fmt.Errorf("box host config %s: %s lies in the project %s, where a box can rewrite it; move the config outside the project, or start dax in a directory that does not hold it", h.path, p, project)
		}
	}
	return nil
}

// resolvedPath is p with its links followed, or p cleaned when they cannot be.
func resolvedPath(p string) string {
	if at, err := filepath.EvalSymlinks(p); err == nil {
		return at
	}
	return filepath.Clean(p)
}

// liesIn reports whether the path p is dir or lies under it.
func liesIn(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// maxLinks bounds the links followed to a config.
const maxLinks = 40

// hop is a link gone through to a config.
type hop struct {
	at   string
	info fs.FileInfo
}

// openFollowing opens, to read, the file path ends at: a link is followed,
// since a dotfile manager links a config into place. The file is opened once,
// following no link, so what is then checked is what is read. through is the
// paths gone through, the one named, each link's target and the file, and
// links those among them that are links.
func openFollowing(path string) (f *os.File, through []string, links []hop, err error) {
	at, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, nil, err
	}
	file, err := filepath.EvalSymlinks(at)
	if err != nil {
		return nil, nil, nil, err
	}
	for range maxLinks {
		through = append(through, at)
		info, err := os.Lstat(at)
		if err != nil {
			return nil, nil, nil, err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			break
		}
		links = append(links, hop{at, info})
		to, err := os.Readlink(at)
		if err != nil {
			return nil, nil, nil, err
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join(resolvedPath(filepath.Dir(at)), to)
		}
		at = to
	}
	through = append(through, file)
	// O_NONBLOCK so that opening a FIFO does not wait for a writer.
	f, err = os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	return f, through, links, nil
}

// checkTrust refuses a config, open as f and reached by links, that a user
// other than euid and root could change: the rules of workspace-mcp's box
// command, but for links, which must be the user's or root's.
func checkTrust(f *os.File, links []hop, euid int) error {
	for _, l := range links {
		if err := checkOwner(l.info, euid); err != nil {
			return fmt.Errorf("the link %s: %w", l.at, err)
		}
	}
	info, err := f.Stat()
	if err == nil {
		err = checkOwn(info, euid)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", f.Name(), err)
	}
	return nil
}

// checkOwner refuses a file or link that neither the user euid nor root owns.
func checkOwner(info fs.FileInfo, euid int) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("its owner cannot be read on this system")
	}
	if st.Uid != 0 && int64(st.Uid) != int64(euid) {
		return fmt.Errorf("it is owned by user %d, not by you or root: make it yours (chown)", st.Uid)
	}
	return nil
}

// checkOwn refuses a file that openOwn does not take from the user euid.
func checkOwn(info fs.FileInfo, euid int) error {
	if !info.Mode().IsRegular() {
		return errors.New("it is not a regular file")
	}
	if err := checkOwner(info, euid); err != nil {
		return err
	}
	if perm := info.Mode().Perm(); perm&0o022 != 0 {
		return fmt.Errorf("it is writable by group or others (mode %#o): take that away (chmod go-w)", perm)
	}
	return nil
}
