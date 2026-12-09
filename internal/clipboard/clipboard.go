// Package clipboard reads the image the person's clipboard holds, on the
// machine dax's front runs on: the person put it there, so it is theirs,
// as a line they type is, and no file of any workspace. Each platform's
// clipboard is reached through the program that platform offers, a fixed
// command no model names: powershell.exe under WSL and on Windows (the
// Windows clipboard, where a screenshot lands), wl-paste on Wayland, xclip
// on X11 and osascript on macOS.
package clipboard

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
)

// ErrNoImage is the clipboard holding no image.
var ErrNoImage = errors.New("the clipboard holds no image")

// ErrNoReader is a platform with no program to read its clipboard.
var ErrNoReader = errors.New("no clipboard reader: install wl-clipboard (Wayland) or xclip (X11)")

// timeout bounds one read: powershell.exe under WSL takes about a second.
const timeout = 15 * time.Second

// reader reads the clipboard's image through one program.
type reader struct {
	name string
	read func(ctx context.Context) ([]byte, error)
}

// env is what the choice of a reader looks at, so a test can give its
// own.
type env struct {
	goos     string
	getenv   func(string) string
	lookPath func(string) (string, error)
	exists   func(string) bool
	run      func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func osEnv() env {
	return env{
		goos:     runtime.GOOS,
		getenv:   os.Getenv,
		lookPath: exec.LookPath,
		exists:   func(p string) bool { _, err := os.Stat(p); return err == nil },
		run:      run,
	}
}

// Image is the image the clipboard holds, its bytes as the clipboard
// gives them (a PNG from every reader but a JPEG or GIF one may give on
// Wayland and X11). ErrNoImage when it holds none; ErrNoReader when no
// reader runs here.
func Image(ctx context.Context) ([]byte, error) {
	return osEnv().image(ctx)
}

func (e env) image(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rs := e.readers()
	if len(rs) == 0 {
		return nil, ErrNoReader
	}
	var errs []error
	for _, r := range rs {
		data, err := r.read(ctx)
		if err == nil {
			return data, nil
		}
		if !errors.Is(err, ErrNoImage) {
			err = fmt.Errorf("%s: %w", r.name, err)
		}
		errs = append(errs, err)
	}
	if len(errs) == 1 {
		return nil, errs[0]
	}
	// Each reader that found no image says so: the clipboard has none.
	for _, err := range errs {
		if !errors.Is(err, ErrNoImage) {
			return nil, errors.Join(errs...)
		}
	}
	return nil, ErrNoImage
}

// readers are the readers that may run here, in the order they are
// tried: under WSL the Windows clipboard first, since that is where a
// screenshot lands.
func (e env) readers() []reader {
	var rs []reader
	if p, ok := e.powershell(); ok {
		rs = append(rs, reader{"powershell.exe", func(ctx context.Context) ([]byte, error) { return e.windows(ctx, p) }})
	}
	if e.goos == "darwin" {
		if p, err := e.lookPath("osascript"); err == nil {
			rs = append(rs, reader{"osascript", func(ctx context.Context) ([]byte, error) { return e.mac(ctx, p) }})
		}
		return rs
	}
	if e.getenv("WAYLAND_DISPLAY") != "" {
		if p, err := e.lookPath("wl-paste"); err == nil {
			rs = append(rs, reader{"wl-paste", func(ctx context.Context) ([]byte, error) { return e.wayland(ctx, p) }})
		}
	}
	if e.getenv("DISPLAY") != "" {
		if p, err := e.lookPath("xclip"); err == nil {
			rs = append(rs, reader{"xclip", func(ctx context.Context) ([]byte, error) { return e.x11(ctx, p) }})
		}
	}
	return rs
}

// powershell is the Windows PowerShell to read the Windows clipboard
// with: on Windows, or under WSL (WSL_DISTRO_NAME, or the interop
// binfmt WSL registers), through its interop.
func (e env) powershell() (string, bool) {
	wsl := e.goos == "linux" && (e.getenv("WSL_DISTRO_NAME") != "" || e.exists("/proc/sys/fs/binfmt_misc/WSLInterop"))
	if e.goos != "windows" && !wsl {
		return "", false
	}
	if p, err := e.lookPath("powershell.exe"); err == nil {
		return p, true
	}
	if wsl {
		p := "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe"
		if e.exists(p) {
			return p, true
		}
	}
	return "", false
}

// psNoImage is the exit status windowsScript ends with when the clipboard
// holds no image.
const psNoImage = 3

// windowsScript writes the clipboard's image to stdout as base64 text,
// which no console code page or interop pipe changes: its "PNG" format
// when an application put one there (a browser's, which keeps the
// alpha), else its bitmap (a screenshot's) encoded as a PNG.
var windowsScript = fmt.Sprintf(`$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$d = [System.Windows.Forms.Clipboard]::GetDataObject()
$bytes = $null
if ($d -ne $null -and $d.GetDataPresent('PNG')) {
  $s = $d.GetData('PNG')
  if ($s -is [System.IO.MemoryStream]) { $bytes = $s.ToArray() }
}
if ($bytes -eq $null) {
  $img = [System.Windows.Forms.Clipboard]::GetImage()
  if ($img -eq $null) { exit %d }
  $ms = New-Object System.IO.MemoryStream
  $img.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
  $bytes = $ms.ToArray()
}
[Console]::Out.Write([Convert]::ToBase64String($bytes))
`, psNoImage)

// encodedCommand is script as PowerShell's -EncodedCommand takes it:
// UTF-16LE, base64, so no shell or interop quoting touches it.
func encodedCommand(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func (e env) windows(ctx context.Context, ps string) ([]byte, error) {
	out, err := e.run(ctx, ps, "-NoProfile", "-NonInteractive", "-STA", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodedCommand(windowsScript))
	if code, ok := exitCode(err); ok && code == psNoImage {
		return nil, ErrNoImage
	}
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, fmt.Errorf("its output is not base64: %w", err)
	}
	if len(data) == 0 {
		return nil, ErrNoImage
	}
	return data, nil
}

// imageTypes are the media types asked of Wayland's and X11's
// clipboards, in the order they are preferred.
var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// offered is the first of imageTypes that types, one a line, lists.
func offered(types []byte) (string, bool) {
	have := map[string]bool{}
	for t := range strings.FieldsSeq(string(types)) {
		have[t] = true
	}
	for _, t := range imageTypes {
		if have[t] {
			return t, true
		}
	}
	return "", false
}

func (e env) wayland(ctx context.Context, p string) ([]byte, error) {
	types, err := e.run(ctx, p, "--list-types")
	if err != nil {
		// wl-paste fails when the clipboard is empty.
		return nil, ErrNoImage
	}
	t, ok := offered(types)
	if !ok {
		return nil, ErrNoImage
	}
	return e.run(ctx, p, "--no-newline", "--type", t)
}

func (e env) x11(ctx context.Context, p string) ([]byte, error) {
	types, err := e.run(ctx, p, "-selection", "clipboard", "-t", "TARGETS", "-o")
	if err != nil {
		return nil, ErrNoImage
	}
	t, ok := offered(types)
	if !ok {
		return nil, ErrNoImage
	}
	return e.run(ctx, p, "-selection", "clipboard", "-t", t, "-o")
}

// mac writes the clipboard's PNG to a file of a temporary directory, as
// AppleScript cannot write binary data to stdout, and reads it back.
func (e env) mac(ctx context.Context, p string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "dax-clipboard-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir) //nolint:errcheck // a temporary directory left behind is harmless.
	f := filepath.Join(dir, "clipboard.png")
	script := `on run argv
set p to POSIX file (item 1 of argv)
try
set d to (the clipboard as «class PNGf»)
on error
error number 3
end try
set f to open for access p with write permission
set eof f to 0
write d to f
close access f
end run`
	if _, err := e.run(ctx, p, "-e", script, f); err != nil {
		return nil, ErrNoImage
	}
	return os.ReadFile(f)
}

// run runs name with args and returns its stdout; an error carries the
// first line of its stderr.
func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return nil, &runError{err: err, stderr: line}
		}
		return nil, err
	}
	return out, nil
}

type runError struct {
	err    error
	stderr string
}

func (e *runError) Error() string { return e.err.Error() + ": " + e.stderr }
func (e *runError) Unwrap() error { return e.err }

// exitCode is the exit status err carries: an *exec.ExitError's, or a
// test's error that says one.
func exitCode(err error) (int, bool) {
	var ee interface{ ExitCode() int }
	if errors.As(err, &ee) {
		return ee.ExitCode(), true
	}
	return 0, false
}
