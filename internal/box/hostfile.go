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
// read by command: or file: and lies in project, as it is named or with its
// links followed, where a box may rewrite it. A config read from no file, and
// an empty project, pass.
func (h HostConfig) CheckOutside(project string) error {
	if h.path == "" || project == "" || !h.readsHere() {
		return nil
	}
	path, err := filepath.Abs(h.path)
	if err != nil {
		return fmt.Errorf("box host config %s: %w", h.path, err)
	}
	dir, err := filepath.Abs(project)
	if err != nil {
		return fmt.Errorf("box host config %s: %w", h.path, err)
	}
	at, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("box host config %s: %w", h.path, err)
	}
	followed, err := filepath.EvalSymlinks(dir)
	if err != nil {
		followed = dir
	}
	if liesIn(path, dir) || liesIn(path, followed) || liesIn(at, followed) {
		return fmt.Errorf("box host config %s: it declares a secret read by command: or file:, and it lies in the project %s, where a box can rewrite it; move it outside the project, to ~/.config/dax/box-host.json say", h.path, project)
	}
	return nil
}

// liesIn reports whether the path p is dir or lies under it.
func liesIn(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// openOwn opens the file at path to read it, by the rules of workspace-mcp's
// box command: it refuses a link, a file that is not regular, one that neither
// this user nor root owns and one that a group or others may write. The checks
// are made on the file that was opened, so what is read is what was checked.
func openOwn(path string) (*os.File, error) {
	// O_NONBLOCK so that opening a FIFO does not wait for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, errors.New("it is a link: name the file itself")
	}
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		err = checkOwn(info, os.Geteuid())
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// checkOwn refuses a file that openOwn does not take from the user euid.
func checkOwn(info fs.FileInfo, euid int) error {
	if !info.Mode().IsRegular() {
		return errors.New("it is not a regular file")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("its owner cannot be read on this system")
	}
	if st.Uid != 0 && int64(st.Uid) != int64(euid) {
		return fmt.Errorf("it is owned by user %d, not by you or root: make it yours (chown)", st.Uid)
	}
	if perm := info.Mode().Perm(); perm&0o022 != 0 {
		return fmt.Errorf("it is writable by group or others (mode %#o): take that away (chmod go-w)", perm)
	}
	return nil
}
