package boxplace

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type reply struct {
	out string
	err error
}

// verb is the docker verb of args, "image inspect" for an image's.
func verb(args []string) string {
	if args[0] == "image" {
		return "image " + args[1]
	}
	return args[0]
}

// fake is a Runner that answers each verb from answers and records what it
// was given.
type fake struct {
	answers map[string][]reply
	calls   [][]string
	stdins  map[string][]byte
}

func (f *fake) Docker(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	v := verb(args)
	q := f.answers[v]
	if len(q) == 0 {
		return nil, nil
	}
	f.answers[v] = q[1:]
	return []byte(q[0].out), q[0].err
}

func (f *fake) DockerCall(ctx context.Context, c Call) ([]byte, error) {
	if f.stdins == nil {
		f.stdins = map[string][]byte{}
	}
	f.stdins[verb(c.Args)] = c.Stdin
	return f.Docker(ctx, c.Args...)
}

func (f *fake) verbs() []string {
	var v []string
	for _, c := range f.calls {
		v = append(v, verb(c))
	}
	return v
}

func (f *fake) call(v string) []string {
	i := slices.IndexFunc(f.calls, func(c []string) bool { return verb(c) == v })
	if i < 0 {
		return nil
	}
	return f.calls[i]
}

func TestNameFor(t *testing.T) {
	for _, tc := range []struct{ dir, prefix string }{
		{"/home/me/src/app", "dax-app-"},
		{"/home/me/src/My App!", "dax-my-app-"},
		{"/home/me/src/.hidden", "dax-hidden-"},
		{"/", "dax-root-"},
		{"/x/" + strings.Repeat("a", 40), "dax-" + strings.Repeat("a", 32) + "-"},
	} {
		got := NameFor(tc.dir)
		if !strings.HasPrefix(got, tc.prefix) || len(got) != len(tc.prefix)+8 {
			t.Errorf("NameFor(%q) = %q, want %q and eight hex digits", tc.dir, got, tc.prefix)
		}
		if NameFor(tc.dir) != got {
			t.Errorf("NameFor(%q) is not stable", tc.dir)
		}
	}
	if NameFor("/a/app") == NameFor("/b/app") {
		t.Error("two projects with one base share a name")
	}
}

func TestCheckMounts(t *testing.T) {
	const home = "/home/me"
	for _, tc := range []struct {
		dir, bin string
		err      string
	}{
		{dir: "/home/me/src/app", bin: "/home/me/go/bin/dax"},
		{dir: "/srv/app", bin: "/usr/local/bin/dax"},
		{dir: "/home/meow", bin: "/usr/bin/dax"},
		{dir: "/", bin: "/usr/bin/dax", err: "home directory"},
		{dir: "/home", bin: "/usr/bin/dax", err: "home directory"},
		{dir: "/home/me", bin: "/usr/bin/dax", err: "home directory"},
		{dir: "/home/me/", bin: "/usr/bin/dax", err: "home directory"},
		{dir: "/home/me/a:b", bin: "/usr/bin/dax", err: "colon"},
		{dir: "/home/me/src/app", bin: "/opt/x:y/dax", err: "colon"},
	} {
		err := CheckMounts(tc.dir, tc.bin, home)
		if tc.err == "" && err != nil {
			t.Errorf("CheckMounts(%q, %q) = %v", tc.dir, tc.bin, err)
		}
		if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("CheckMounts(%q, %q) = %v, want one naming %q", tc.dir, tc.bin, err, tc.err)
		}
	}
}

func TestResolveSecret(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("from-a-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := SecretResolver{LookupEnv: func(k string) (string, bool) {
		if k == "SET" {
			return "from-env", true
		}
		return "", false
	}}
	for _, tc := range []struct{ ref, want, err string }{
		{ref: "env:SET", want: "from-env"},
		{ref: "env:UNSET", err: "executor.pass_env"},
		{ref: "command:printf '  from-a-command\\n'", want: "from-a-command"},
		{ref: "command:echo leaked-output >&2; exit 3", err: "exit 3"},
		{ref: "command:true", err: "gave nothing"},
		{ref: "file:" + token, want: "from-a-file"},
		{ref: "file:" + filepath.Join(dir, "none"), err: "no such file"},
		{ref: "file:" + empty, err: "empty"},
	} {
		got, err := c.Resolve(context.Background(), tc.ref)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.ref, err, tc.err)
			}
			if err != nil && strings.Contains(err.Error(), "leaked-output") {
				t.Errorf("%s: a command's output in the error: %v", tc.ref, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s = %q, %v; want %q", tc.ref, got, err, tc.want)
		}
	}
}
