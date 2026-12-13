package box

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fetchTestManifest is the manifest of the box a fetch test makes a fetch for.
func fetchTestManifest() Manifest {
	return Manifest{Box: "dax-app-12345678", Image: "golang:1.26-bookworm", Runtime: "runsc", UID: 1000, GID: 1000, Binary: "/host/dax"}
}

// TestFetchSidecarArgs checks the exact arguments of a fetch's sidecar: the
// fetch labels, the egress network and the fetch network at its address, and
// the proxy it runs.
func TestFetchSidecarArgs(t *testing.T) {
	got := FetchSidecarArgs("dax-app-12345678", "golang:1.26-bookworm", "/host/dax", 1000, 1000, "172.31.0.2", "/state/rules")
	want := []string{
		"run", "-d", "--init",
		"--name", "dax-app-12345678-fetch-proxy",
		"--label", "dax.box=1", "--label", "dax.box.fetch=dax-app-12345678",
		"--runtime", "runc",
		"--user", "1000:1000",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--memory", "128m", "--memory-swap", "128m",
		"--pids-limit", "64",
		"--network", "name=dax-box-egress",
		"--network", "name=dax-app-12345678-fetch-net,ip=172.31.0.2",
		"-v", "/host/dax:/usr/local/bin/dax:ro",
		"-v", "/state/rules:/etc/dax-box:ro",
		"golang:1.26-bookworm",
		"/usr/local/bin/dax", "box", "proxy", "--listen", "172.31.0.2:3128", "--rules", "/etc/dax-box/egress.json",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FetchSidecarArgs =\n%q\nwant\n%q", got, want)
	}
}

// TestFetchRuleHosts checks that a host's port is cut off, duplicates are
// dropped and the order is kept.
func TestFetchRuleHosts(t *testing.T) {
	cases := []struct {
		name  string
		hosts []string
		want  []string
	}{
		{name: "none", hosts: nil, want: nil},
		{name: "ports cut, duplicates dropped, order kept", hosts: []string{"registry.npmjs.org:443", "example.com", "registry.npmjs.org", "pypi.org:443", "example.com:80"}, want: []string{"registry.npmjs.org", "example.com", "pypi.org"}},
		{name: "a host with no port", hosts: []string{"proxy.golang.org"}, want: []string{"proxy.golang.org"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fetchRuleHosts(tc.hosts); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("fetchRuleHosts(%q) = %q, want %q", tc.hosts, got, tc.want)
			}
		})
	}
}

// TestUpFetch checks the docker calls that make a fetch's network and sidecar,
// the rules it writes, and that a fetch which fails takes its network down.
func TestUpFetch(t *testing.T) {
	m := fetchTestManifest()
	hosts := []string{"registry.npmjs.org:443", "registry.npmjs.org"}
	const subnet = "172.31.0.0/16 \n"
	cases := []struct {
		name    string
		answers map[string][]answer
		err     string   // part of the error, "" for none
		verbs   []string // the docker calls by verb
	}{
		{
			name:    "the network, the rules and the sidecar, which answers",
			answers: map[string][]answer{"network inspect": {{out: subnet}}},
			verbs:   []string{"network inspect egress", "network create", "network inspect", "network rm", "network create", "run proxy", "exec check"},
		},
		{
			name:    "a sidecar that does not answer is taken down",
			answers: map[string][]answer{"network inspect": {{out: subnet}}, "exec check": {{err: errors.New("no answer")}}},
			err:     "does not answer",
			verbs:   []string{"network inspect egress", "network create", "network inspect", "network rm", "network create", "run proxy", "exec check", "logs", "ps fetch", "network ls fetch"},
		},
		{
			name:    "a sidecar that does not start is taken down",
			answers: map[string][]answer{"network inspect": {{out: subnet}}, "run proxy": {{err: errors.New("boom")}}},
			err:     "fetch sidecar",
			verbs:   []string{"network inspect egress", "network create", "network inspect", "network rm", "network create", "run proxy", "ps fetch", "network ls fetch"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: tc.answers}
			c := &Client{Runner: f}
			rules := t.TempDir()
			ip, err := c.upFetch(context.Background(), m, hosts, rules)
			switch {
			case tc.err == "" && err != nil:
				t.Fatalf("upFetch: %v", err)
			case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
				t.Fatalf("upFetch error = %v, want one with %q", err, tc.err)
			}
			if got := f.verbs(); !reflect.DeepEqual(got, tc.verbs) {
				t.Errorf("docker calls = %q, want %q", got, tc.verbs)
			}
			if tc.err != "" {
				return
			}
			if ip != "172.31.0.2" {
				t.Errorf("sidecar address = %s, want 172.31.0.2", ip)
			}
			if got := f.call("run proxy"); !reflect.DeepEqual(got, FetchSidecarArgs(m.Box, m.Image, m.Binary, m.UID, m.GID, ip, rules)) {
				t.Errorf("sidecar run = %q", got)
			}
			want := Rules{Internet: InternetAllow, Allow: []string{"registry.npmjs.org"}}
			if got, err := ReadRules(filepath.Join(rules, RulesFile)); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("rules = %+v, %v; want %+v", got, err, want)
			}
		})
	}
}

// TestDownFetch checks that a fetch's labelled containers go first and then
// its networks, that one already gone is no error, and that a failure is
// reported.
func TestDownFetch(t *testing.T) {
	cases := []struct {
		name    string
		answers map[string][]answer
		removed bool
		err     string
		verbs   []string
	}{
		{
			name:    "containers, then networks",
			answers: map[string][]answer{"ps fetch": {{out: "c1\nc2\n"}}, "network ls fetch": {{out: "n1\n"}}},
			removed: true,
			verbs:   []string{"ps fetch", "rm", "rm", "network ls fetch", "network rm"},
		},
		{
			name:    "one already gone is no error",
			answers: map[string][]answer{"ps fetch": {{out: "c1\n"}}, "rm": {{err: errors.New("Error: No such container: c1")}}},
			removed: true,
			verbs:   []string{"ps fetch", "rm", "network ls fetch"},
		},
		{
			name:    "a failure is reported",
			answers: map[string][]answer{"network ls fetch": {{out: "n1\n"}}, "network rm": {{err: errors.New("in use")}}},
			removed: true,
			err:     "in use",
			verbs:   []string{"ps fetch", "network ls fetch", "network rm"},
		},
		{
			name:  "nothing left",
			verbs: []string{"ps fetch", "network ls fetch"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: tc.answers}
			if f.answers == nil {
				f.answers = map[string][]answer{}
			}
			c := &Client{Runner: f}
			removed, err := c.downFetch(context.Background(), "dax-app-12345678")
			if removed != tc.removed {
				t.Errorf("removed = %v, want %v", removed, tc.removed)
			}
			if tc.err == "" && err != nil {
				t.Errorf("downFetch: %v", err)
			}
			if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("downFetch error = %v, want one with %q", err, tc.err)
			}
			if got := f.verbs(); !reflect.DeepEqual(got, tc.verbs) {
				t.Errorf("docker calls = %q, want %q", got, tc.verbs)
			}
		})
	}
}

// TestRemoveContainerWithAFetchLeftBehind checks that a fetch a crash left
// goes with its box, and that a box with no fetch leftovers is removed as
// before.
func TestRemoveContainerWithAFetchLeftBehind(t *testing.T) {
	cases := []struct {
		name    string
		answers map[string][]answer
		left    bool
		verbs   []string
	}{
		{
			name:    "a fetch container is removed and counts as left",
			answers: map[string][]answer{"ps fetch": {{out: "fc1\n"}}},
			left:    true,
			verbs:   []string{"ps fetch", "rm", "network ls fetch", "ps proxy", "network ls"},
		},
		{
			name:  "no fetch leftovers",
			left:  false,
			verbs: []string{"ps fetch", "network ls fetch", "ps proxy", "network ls"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: tc.answers}
			if f.answers == nil {
				f.answers = map[string][]answer{}
			}
			c := &Client{Runner: f, StateDir: t.TempDir(), DataDir: t.TempDir()}
			left, err := c.removeContainer(context.Background(), "dax-app-12345678", false)
			if err != nil {
				t.Fatalf("removeContainer: %v", err)
			}
			if left != tc.left {
				t.Errorf("left = %v, want %v", left, tc.left)
			}
			if got := f.verbs(); !reflect.DeepEqual(got, tc.verbs) {
				t.Errorf("docker calls = %q, want %q", got, tc.verbs)
			}
		})
	}
}
