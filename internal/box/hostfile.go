package box

// This file is the trust a box host config's file needs when it declares a
// secret this machine reads by running a line or reading a file: whoever can
// write the config says what runs here, and which file's content is sent to a
// unit. So it is the user's own or root's, not writable by others, and outside
// the project a box writes.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// readsHere reports whether h declares a secret this machine reads by running
// a command: line or reading a file: path.
func (h HostConfig) readsHere() bool {
	for _, u := range h.Units {
		for _, ref := range u.Secrets {
			if kind, _, _ := strings.Cut(ref, ":"); kind == "command" || kind == "file" {
				return true
			}
		}
	}
	return false
}

// CheckOutside refuses a config LoadHostConfig read that declares a secret
// read by command: or file: and lies in project, where a box may rewrite it:
// the path it was named by, each link on the way and the file they end at, as
// they are and with their directories' links followed. A config read from no
// file, and an empty project, pass.
func (h HostConfig) CheckOutside(project string) error {
	if h.path == "" || project == "" || !h.readsHere() {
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
			return fmt.Errorf("box host config %s: it declares a secret read by command: or file:, and %s lies in the project %s, where a box can rewrite it; move it outside the project, to ~/.config/dax/box-host.json say", h.path, p, project)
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

// openOwn opens, to read, the file path ends at, by the rules of
// workspace-mcp's box command but for links: one is followed, since a dotfile
// manager links a config into place, and each on the way must be this user's
// or root's. The file must be regular, this user's or root's, and writable by
// no group or other. It is opened once, following no link, and checked open,
// so what is read is what was checked. through is the paths gone through: the
// one named, each link's target and the file.
func openOwn(path string) (f *os.File, through []string, err error) {
	at, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	file, err := filepath.EvalSymlinks(at)
	if err != nil {
		return nil, nil, err
	}
	for range maxLinks {
		through = append(through, at)
		info, err := os.Lstat(at)
		if err != nil {
			return nil, nil, err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			break
		}
		if err := checkOwner(info, os.Geteuid()); err != nil {
			return nil, nil, fmt.Errorf("the link %s: %w", at, err)
		}
		to, err := os.Readlink(at)
		if err != nil {
			return nil, nil, err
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
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil {
		err = checkOwn(info, os.Geteuid())
	}
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	return f, through, nil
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
