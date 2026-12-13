package box

import (
	"context"
	"errors"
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

// TestInternalNetworkChecksTheGateway: the network made is inspected for its
// gateway option once it is made, and a box's address is given on it.
func TestInternalNetworkChecksTheGateway(t *testing.T) {
	f := &fake{answers: map[string][]answer{"network inspect": {{out: "172.30.0.0/16 \n"}}}}
	c := &Client{Runner: f}
	ip, err := c.internalNetwork(context.Background(), NetworkName("dax-app-12345678"), []string{"--label", Label + "=1"})
	if err != nil {
		t.Fatalf("internalNetwork: %v", err)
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

// TestInternalNetworkChecksTheDockerVersion: a docker server older than 28, or
// one whose version is not a number, is refused before any network is made;
// 28 and newer, with or without a leading v, are let through.
func TestInternalNetworkChecksTheDockerVersion(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		err       error
		want      string // the error's text, or empty for a network made
	}{
		{name: "29.9.2", out: "29.9.2\n"},
		{name: "28.0.0", out: "28.0.0\n"},
		{name: "v28.1.1", out: "v28.1.1\n"},
		{name: "27.5.1", out: "27.5.1\n", want: "Docker 28 or newer is needed"},
		{name: "an empty answer", out: "", want: "Docker 28 or newer is needed"},
		{name: "garbage", out: "garbage\n", want: "Docker 28 or newer is needed"},
		{name: "no docker server", err: errors.New("Cannot connect to the Docker daemon"), want: "Cannot connect to the Docker daemon"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: map[string][]answer{
				"version":         {{out: tc.out, err: tc.err}},
				"network inspect": {{out: "172.30.0.0/16 \n"}},
			}}
			c := &Client{Runner: f}
			_, err := c.internalNetwork(context.Background(), NetworkName("dax-app-12345678"), []string{"--label", Label + "=1"})
			if tc.want == "" {
				if err != nil {
					t.Fatalf("internalNetwork: %v", err)
				}
				if got := filterVerb(f.calls, "network create"); len(got) != 2 {
					t.Errorf("network creates = %q, want the network made", got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("internalNetwork = %v, want an error with %q", err, tc.want)
			}
			if got := filterVerb(f.calls, "network create"); len(got) != 0 {
				t.Errorf("a network was made: %q", got)
			}
		})
	}
}

// TestCheckDockerVersionRunsOncePerClient: a Client that has seen a docker of
// 28 or newer asks for its version once, however many networks it makes.
func TestCheckDockerVersionRunsOncePerClient(t *testing.T) {
	f := &fake{answers: map[string][]answer{"network inspect": {{out: "172.30.0.0/16 \n"}}}}
	c := &Client{Runner: f}
	for range 2 {
		if _, err := c.internalNetwork(context.Background(), NetworkName("dax-app-12345678"), []string{"--label", Label + "=1"}); err != nil {
			t.Fatalf("internalNetwork: %v", err)
		}
	}
	if got := filterVerb(f.calls, "version"); len(got) != 1 {
		t.Errorf("version calls = %q, want one", got)
	}
	if got := filterVerb(f.calls, "network create"); len(got) != 4 {
		t.Errorf("network creates = %d, want two per network", len(got))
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
			if err == nil || !strings.Contains(err.Error(), "did not isolate its gateway (Docker 28 or newer is needed)") {
				t.Fatalf("boxNetwork = %v, want the gateway refusal", err)
			}
			last := f.calls[len(f.calls)-1]
			if verb(last) != "network rm" || last[len(last)-1] != NetworkName("dax-app-12345678") {
				t.Errorf("the last call is %q, want the network removed", last)
			}
		})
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
