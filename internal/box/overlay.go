package box

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// metacopyFile is where the kernel shows that overlay has the metacopy
// option: it exists where the option does. A variable, so a test can
// point it at a file of its own.
var metacopyFile = "/sys/module/overlay/parameters/metacopy"

// metacopy reports whether the kernel has overlay's metacopy option.
func (c *Client) metacopy() bool {
	_, err := os.Stat(metacopyFile)
	return err == nil
}

// CheckOverlayHost refuses clone mode on a docker that cannot mount an
// overlay for a box: dockerd must run as root on this machine, which
// rootless docker and Docker Desktop's VM do not.
func (c *Client) CheckOverlayHost(ctx context.Context) error {
	out, err := c.Runner.Docker(ctx, "info", "--format", "{{json .}}")
	if err != nil {
		return fmt.Errorf("box: docker info: %w", err)
	}
	var info struct {
		SecurityOptions []string
		OperatingSystem string
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return fmt.Errorf("box: docker info: %w", err)
	}
	const need = "box: clone mode needs dockerd running as root on this machine"
	for _, opt := range info.SecurityOptions {
		if strings.Contains(opt, "name=rootless") {
			return fmt.Errorf("%s; this docker runs rootless (%s), so use files.project rw", need, opt)
		}
	}
	if strings.Contains(info.OperatingSystem, "Docker Desktop") {
		return fmt.Errorf("%s; this docker is Docker Desktop's VM, so use files.project rw", need)
	}
	return nil
}

// CheckOverlayPath refuses a path an overlay cannot name: one that is not
// absolute, or holds ':' or ',', which neither docker's -v nor overlay's
// options can carry.
func CheckOverlayPath(p string) error {
	if !filepath.IsAbs(p) {
		return fmt.Errorf("box: overlay path %q is not absolute", p)
	}
	if strings.ContainsAny(p, ":,") {
		return fmt.Errorf("box: overlay path %q holds ':' or ','; neither docker's -v nor overlay's options can carry it", p)
	}
	return nil
}

// Overlay is a box's overlay volume: its lower directory is the host's,
// and what the box writes goes to Upper, with Work as overlay's scratch.
type Overlay struct {
	Volume string `json:"volume"`
	Lower  string `json:"lower"`
	Upper  string `json:"upper"`
	Work   string `json:"work"`
}

// MakeOverlay makes the box's overlay number n: a local volume of
// type overlay over lower, its upper and work directories under dir in
// dir/<n>. lower must exist; the caller decides what a missing one means.
func (c *Client) MakeOverlay(ctx context.Context, box, lower, dir string, n int) (Overlay, error) {
	for _, p := range []string{lower, dir} {
		if err := CheckOverlayPath(p); err != nil {
			return Overlay{}, err
		}
	}
	fi, err := os.Stat(lower)
	if err != nil {
		return Overlay{}, fmt.Errorf("box: overlay lower directory %s: %w", lower, err)
	}
	if !fi.IsDir() {
		return Overlay{}, fmt.Errorf("box: overlay lower %s is not a directory", lower)
	}
	sub := filepath.Join(dir, strconv.Itoa(n))
	ov := Overlay{
		Volume: box + "-ov-" + strconv.Itoa(n),
		Lower:  lower,
		Upper:  filepath.Join(sub, "upper"),
		Work:   filepath.Join(sub, "work"),
	}
	for _, p := range []string{ov.Upper, ov.Work} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return Overlay{}, fmt.Errorf("box: overlay directory: %w", err)
		}
	}
	opts := "lowerdir=" + ov.Lower + ",upperdir=" + ov.Upper + ",workdir=" + ov.Work
	if c.metacopy() {
		opts += ",metacopy=on"
	}
	args := []string{
		"volume", "create", "--driver", "local",
		"--opt", "type=overlay", "--opt", "device=overlay", "--opt", "o=" + opts,
		"--label", labelOwner + "=" + box, ov.Volume,
	}
	if _, err := c.Runner.Docker(ctx, args...); err != nil {
		return Overlay{}, fmt.Errorf("box: overlay volume %s: %w", ov.Volume, err)
	}
	return ov, nil
}

// RemoveOverlays removes the box's overlay volumes and then the directory
// dir that holds their upper and work directories. Overlay leaves work
// owned by root, so dir is emptied through a container of image. Each
// step's error is collected, not the first returned, so a later call can
// retry what is left; a dir whose wipe failed is kept for that retry. An
// empty dir means there is none to remove.
func (c *Client) RemoveOverlays(ctx context.Context, box, image, dir string) error {
	if dir != "" {
		if err := CheckOverlayPath(dir); err != nil {
			return err
		}
	}
	var errs []error
	out, err := c.Runner.Docker(ctx, "volume", "ls", "-q", "--filter", "label="+labelOwner+"="+box)
	if err != nil {
		errs = append(errs, fmt.Errorf("box: list overlay volumes: %w", err))
	}
	for _, name := range lines(out) {
		if !strings.HasPrefix(name, box+"-ov-") {
			continue
		}
		if _, err := c.Runner.Docker(ctx, "volume", "rm", "-f", name); err != nil {
			errs = append(errs, fmt.Errorf("box: remove overlay volume %s: %w", name, err))
		}
	}
	if dir != "" {
		if err := wipeOverlayDir(ctx, c.Runner, image, dir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// wipeOverlayDir empties dir through a container of image, then removes
// it. A dir that does not exist is nothing to do. A failed wipe returns
// its error and leaves dir for a later call.
func wipeOverlayDir(ctx context.Context, r Runner, image, dir string) error {
	_, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("box: overlay directory %s: %w", dir, err)
	}
	if _, err := r.Docker(ctx, "run", "--rm", "--user", "0:0", "--network", "none", "-v", dir+":/s", image, "sh", "-c", "rm -rf /s/* /s/.[!.]*"); err != nil {
		return fmt.Errorf("box: empty overlay directory %s: %w", dir, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("box: remove overlay directory %s: %w", dir, err)
	}
	return nil
}
