package clipboard

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
	"unicode/utf16"
)

// exitErr is a program's exit with status code.
type exitErr int

func (e exitErr) Error() string { return "exit status" }
func (e exitErr) ExitCode() int { return int(e) }

var png = []byte("\x89PNG\r\n\x1a\nrest")

// fake is an environment whose programs answer from answers, by the
// program and its first argument.
func fake(goos string, vars map[string]string, paths []string, answers map[string]func() ([]byte, error)) (env, *[]string) {
	var ran []string
	return env{
		goos:   goos,
		getenv: func(k string) string { return vars[k] },
		lookPath: func(name string) (string, error) {
			for _, p := range paths {
				if p == name {
					return "/bin/" + name, nil
				}
			}
			return "", errors.New("not found")
		},
		exists: func(string) bool { return false },
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			line := strings.TrimPrefix(name, "/bin/") + " " + strings.Join(args, " ")
			ran = append(ran, strings.TrimPrefix(name, "/bin/")+" "+args[0])
			for prefix, a := range answers {
				if strings.HasPrefix(line, prefix) {
					return a()
				}
			}
			return nil, errors.New("unexpected " + line)
		},
	}, &ran
}

func answer(b []byte) func() ([]byte, error) { return func() ([]byte, error) { return b, nil } }

func TestTheClipboardsImage(t *testing.T) {
	b64 := []byte(base64.StdEncoding.EncodeToString(png) + "\r\n")
	wsl := map[string]string{"WSL_DISTRO_NAME": "Ubuntu", "WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"}
	for _, tc := range []struct {
		name    string
		goos    string
		vars    map[string]string
		paths   []string
		answers map[string]func() ([]byte, error)
		want    []byte
		err     error
		ran     []string
	}{
		{"wsl reads the Windows clipboard first", "linux", wsl, []string{"powershell.exe", "wl-paste"},
			map[string]func() ([]byte, error){"powershell.exe -NoProfile": answer(b64)}, png, nil, []string{"powershell.exe -NoProfile"}},
		{"wsl falls back to wayland", "linux", wsl, []string{"powershell.exe", "wl-paste"},
			map[string]func() ([]byte, error){
				"powershell.exe -NoProfile": func() ([]byte, error) { return nil, exitErr(psNoImage) },
				"wl-paste --list-types":     answer([]byte("text/plain\nimage/jpeg\nimage/png\n")),
				"wl-paste --no-newline":     answer(png),
			}, png, nil, nil},
		{"wsl with no image anywhere", "linux", wsl, []string{"powershell.exe", "wl-paste"},
			map[string]func() ([]byte, error){
				"powershell.exe -NoProfile": func() ([]byte, error) { return nil, exitErr(psNoImage) },
				"wl-paste --list-types":     answer([]byte("text/plain\n")),
			}, nil, ErrNoImage, nil},
		{"windows", "windows", nil, []string{"powershell.exe"},
			map[string]func() ([]byte, error){"powershell.exe -NoProfile": answer(b64)}, png, nil, nil},
		{"x11", "linux", map[string]string{"DISPLAY": ":0"}, []string{"xclip"},
			map[string]func() ([]byte, error){
				"xclip -selection clipboard -t TARGETS":   answer([]byte("TARGETS\nimage/png\n")),
				"xclip -selection clipboard -t image/png": answer(png),
			}, png, nil, nil},
		{"x11 holding text", "linux", map[string]string{"DISPLAY": ":0"}, []string{"xclip"},
			map[string]func() ([]byte, error){"xclip -selection clipboard -t TARGETS": answer([]byte("UTF8_STRING\n"))}, nil, ErrNoImage, nil},
		{"no reader", "linux", map[string]string{"DISPLAY": ":0"}, nil, nil, nil, ErrNoReader, nil},
		{"a powershell failure is said", "windows", nil, []string{"powershell.exe"},
			map[string]func() ([]byte, error){"powershell.exe -NoProfile": func() ([]byte, error) { return nil, exitErr(1) }}, nil, exitErr(1), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, ran := fake(tc.goos, tc.vars, tc.paths, tc.answers)
			got, err := e.image(t.Context())
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("err %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil || string(got) != string(tc.want) {
				t.Fatalf("got %q, %v", got, err)
			}
			if tc.ran != nil && strings.Join(*ran, ";") != strings.Join(tc.ran, ";") {
				t.Errorf("ran %q, want %q", *ran, tc.ran)
			}
		})
	}
}

func TestOfferedPrefersPNG(t *testing.T) {
	if got, ok := offered([]byte("TARGETS\nimage/gif\nimage/png\n")); !ok || got != "image/png" {
		t.Errorf("offered %q %v", got, ok)
	}
	if _, ok := offered([]byte("UTF8_STRING\n")); ok {
		t.Error("text offered as an image")
	}
}

func TestEncodedCommandIsUTF16LE(t *testing.T) {
	b, err := base64.StdEncoding.DecodeString(encodedCommand("a«"))
	if err != nil {
		t.Fatal(err)
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	if s := string(utf16.Decode(u)); s != "a«" {
		t.Errorf("decoded %q", s)
	}
}

// DAX_CLIPBOARD_LIVE=1 reads this machine's clipboard: a check by hand
// that the reader works where it runs, never in CI.
func TestLiveClipboard(t *testing.T) {
	if os.Getenv("DAX_CLIPBOARD_LIVE") == "" {
		t.Skip("set DAX_CLIPBOARD_LIVE=1 to read this machine's clipboard")
	}
	data, err := Image(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d bytes, starting %q", len(data), data[:min(8, len(data))])
	if out := os.Getenv("DAX_CLIPBOARD_OUT"); out != "" {
		if err := os.WriteFile(out, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
