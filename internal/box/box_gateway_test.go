package box

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// gatewayFake is a fake docker for the network tests: subnet answers the
// network's subnet, and gateway answers its gateway option (nothing for the
// default, isolated). The box's own network is missing before it is made, as
// proxyIP sees it.
func gatewayFake(gateway ...answer) *fake {
	subnet := answer{out: "172.30.0.0/16 \n"}
	missing := answer{err: errors.New("network dax-app-12345678-net not found")}
	f := &fake{answers: map[string][]answer{"network inspect": {missing, subnet}}}
	if len(gateway) > 0 {
		f.answers["network inspect gateway"] = gateway
	}
	return f
}

// TestBoxNetworkChecksTheGateway: the network made is inspected for its
// gateway option once it is made, and a box's address is given on it.
func TestBoxNetworkChecksTheGateway(t *testing.T) {
	f := gatewayFake()
	c := &Client{Runner: f}
	ip, err := c.boxNetwork(context.Background(), "dax-app-12345678")
	if err != nil {
		t.Fatalf("boxNetwork: %v", err)
	}
	if ip != "172.30.0.2" {
		t.Errorf("sidecar address = %q, want 172.30.0.2", ip)
	}
	gw := filterVerb(f.calls, "network inspect gateway")
	if len(gw) != 1 || !strings.Contains(strings.Join(gw[0], " "), "gateway_mode_ipv4") || !slices.Contains(gw[0], NetworkName("dax-app-12345678")) {
		t.Fatalf("gateway inspections = %q, want one of the made network", gw)
	}
	if last := f.calls[len(f.calls)-1]; verb(last) != "network inspect gateway" {
		t.Errorf("the last call is %q; the made network was not kept after its check", last)
	}
}

// TestBoxNetworkRemovesANetworkWithoutTheGateway: a docker that answers no
// isolated gateway for the network it made fails the box's network, and the
// network is removed.
func TestBoxNetworkRemovesANetworkWithoutTheGateway(t *testing.T) {
	for _, tc := range []struct{ name, out string }{
		{"an empty answer", ""},
		{"a gateway address", "172.30.0.1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := gatewayFake(answer{out: tc.out})
			c := &Client{Runner: f}
			_, err := c.boxNetwork(context.Background(), "dax-app-12345678")
			if err == nil || !strings.Contains(err.Error(), "box dax-app-12345678: network dax-app-12345678-net: docker did not isolate its gateway") {
				t.Fatalf("boxNetwork = %v, want the gateway refusal", err)
			}
			last := f.calls[len(f.calls)-1]
			if verb(last) != "network rm" || last[len(last)-1] != NetworkName("dax-app-12345678") {
				t.Errorf("the last call is %q, want the network removed", last)
			}
		})
	}
}

// TestEngineNeedsDocker28 is the Docker Engine's version as a box's network
// needs it, asked of boxNetwork (no network there yet) and of checkIsolated
// (the network there): an engine older than 28, or one whose version does
// not parse, is refused before anything is made or inspected; 28 and newer
// go on.
func TestEngineNeedsDocker28(t *testing.T) {
	const name = "dax-app-12345678"
	for _, tc := range []struct {
		version string
		ok      bool
	}{
		{version: "20.10.24"},
		{version: "27.5.1"},
		{version: ""},
		{version: "garbage"},
		{version: "28.0.0", ok: true},
		{version: "29.9.2", ok: true},
		{version: "28.1.1-rc1", ok: true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			want := fmt.Sprintf("box %s: Docker Engine %q is not known to be 28 or newer, which a box's network needs to have no gateway on this machine; update Docker", name, tc.version)
			for _, fn := range []struct {
				name string
				run  func(c *Client) error
			}{
				{"boxNetwork", func(c *Client) error { _, err := c.boxNetwork(context.Background(), name); return err }},
				{"checkIsolated", func(c *Client) error { return c.checkIsolated(context.Background(), NetworkName(name), name) }},
			} {
				f := gatewayFake()
				f.answers["version"] = []answer{{out: tc.version + "\n"}}
				err := fn.run(&Client{Runner: f})
				if tc.ok {
					if err != nil {
						t.Errorf("%s: %v, want the engine accepted", fn.name, err)
					}
					continue
				}
				if err == nil || err.Error() != want {
					t.Errorf("%s = %v, want %q", fn.name, err, want)
				}
				if len(f.calls) != 1 {
					t.Errorf("%s ran %q after the refusal, want the version asked and nothing else", fn.name, f.calls[1:])
				}
			}
		})
	}
}

// TestRemakeChecksTheEngineFirst: a box made by another dax is not removed
// when the Docker Engine is older than 28; the refusal comes before any other
// session's tools in the box are ended.
func TestRemakeChecksTheEngineFirst(t *testing.T) {
	spec := testSpec(t)
	f := &fake{answers: map[string][]answer{
		"ps":      {{out: "running\t" + specLabel(spec) + "\told\n"}},
		"version": {{out: "27.5.1\n"}},
	}}
	c := &Client{Runner: f, Warn: func(string) { t.Error("warned before the engine was refused") }, StateDir: t.TempDir()}
	if _, err := c.Ensure(context.Background(), spec); err == nil || !strings.Contains(err.Error(), `Docker Engine "27.5.1" is not known to be 28 or newer`) {
		t.Fatalf("Ensure = %v, want the engine refused", err)
	}
	if got := filterVerb(f.calls, "rm"); len(got) != 0 {
		t.Errorf("a remake removed the box: %q", got)
	}
	if got := filterVerb(f.calls, "network rm"); len(got) != 0 {
		t.Errorf("a remake removed the network: %q", got)
	}
}

// TestEngineIsAskedOncePerClient: the version is asked once for a client,
// however many checks it makes, and a version that could not be asked is not
// kept: the next check asks again.
func TestEngineIsAskedOncePerClient(t *testing.T) {
	const name = "dax-app-12345678"
	f := gatewayFake()
	f.answers["version"] = []answer{{err: errors.New("cannot connect to the daemon")}, {out: "29.9.2\n"}}
	c := &Client{Runner: f}
	if _, err := c.boxNetwork(context.Background(), name); err == nil || !strings.Contains(err.Error(), "Docker Engine version: cannot connect") {
		t.Fatalf("boxNetwork with no daemon = %v, want the version's error", err)
	}
	if _, err := c.boxNetwork(context.Background(), name); err != nil {
		t.Fatalf("boxNetwork: %v", err)
	}
	if err := c.checkIsolated(context.Background(), NetworkName(name), name); err != nil {
		t.Fatalf("checkIsolated: %v", err)
	}
	if got := filterVerb(f.calls, "version"); len(got) != 2 {
		t.Errorf("version asked %d times, want 2: the failed one, then the once that answered", len(got))
	}
}

// TestBoxNetworkRefusesANonIsolatedNetworkItReuses: a box whose network was
// made before the gateway was checked is refused, and its network is left
// alone (a running box's network cannot be swapped under it).
func TestBoxNetworkRefusesANonIsolatedNetworkItReuses(t *testing.T) {
	subnet := answer{out: "172.30.0.0/16 \n"}
	f := &fake{answers: map[string][]answer{
		"network inspect":         {subnet},
		"network inspect gateway": {{out: "\n"}},
	}}
	c := &Client{Runner: f}
	_, err := c.boxNetwork(context.Background(), "dax-app-12345678")
	if err == nil || !strings.Contains(err.Error(), "dax box down dax-app-12345678") {
		t.Fatalf("boxNetwork = %v, want a refusal that names dax box down", err)
	}
	if got := filterVerb(f.calls, "network create"); len(got) != 0 {
		t.Errorf("a network was made: %q", got)
	}
	if got := filterVerb(f.calls, "network rm"); len(got) != 0 {
		t.Errorf("the network was removed: %q", got)
	}
}

// TestEnsureRefusesAStoppedBoxOnANonIsolatedNetwork: a stopped box whose
// network has no isolated gateway is not started.
func TestEnsureRefusesAStoppedBoxOnANonIsolatedNetwork(t *testing.T) {
	spec := testSpec(t)
	bin, err := binaryLabel(spec.Binary)
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{answers: map[string][]answer{
		"ps":                      {{out: "exited\t" + specLabel(spec) + "\t" + bin + "\n"}},
		"network inspect":         {{out: "172.30.0.0/16 \n"}},
		"network inspect gateway": {{out: "bridge\n"}},
	}}
	c := &Client{Runner: f, StateDir: t.TempDir()}
	_, err = c.Ensure(context.Background(), spec)
	if err == nil || !strings.Contains(err.Error(), "dax box down "+spec.Name) {
		t.Fatalf("Ensure = %v, want a refusal that names dax box down", err)
	}
	for _, v := range []string{"start", "start proxy", "run proxy"} {
		if slices.Contains(f.verbs(), v) {
			t.Errorf("%q ran on a network without the gateway option: %q", v, f.verbs())
		}
	}
}

// TestRemakeRemovesTheBoxNetwork: a box made by another dax is made again
// with a new network, so a network made before the gateway was checked is
// not reused.
func TestRemakeRemovesTheBoxNetwork(t *testing.T) {
	spec := testSpec(t)
	bin, err := binaryLabel(spec.Binary)
	if err != nil {
		t.Fatal(err)
	}
	same := specLabel(spec)
	row := func(state, bin string) answer { return answer{out: state + "\t" + same + "\t" + bin + "\n"} }
	f := &fake{answers: map[string][]answer{
		"ps": {row("running", "old"), row("running", bin)},
		// The old network is gone once removed, so the new one is made.
		"network inspect": {{err: errors.New("network not found")}, {out: "172.30.0.0/16 \n"}},
	}}
	warned := false
	c := &Client{Runner: f, Warn: func(string) { warned = true }, StateDir: t.TempDir()}
	if _, err := c.Ensure(context.Background(), spec); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !warned {
		t.Error("no warning that the box was made again")
	}
	// The first network removal is the remake's, before the network is made.
	rm := filterVerb(f.calls, "network rm")
	if len(rm) == 0 || rm[0][len(rm[0])-1] != NetworkName(spec.Name) {
		t.Fatalf("network rm calls = %q, want the box's network removed first", rm)
	}
	if got := filterVerb(f.calls, "network create"); len(got) != 2 {
		t.Errorf("network creates = %q, want the box's network made again", got)
	}
}
