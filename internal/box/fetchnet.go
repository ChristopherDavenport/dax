package box

// This file is a fetch's network and egress. A box with no network has no
// sidecar, so a fetch that downloads packages for it gets its own internal
// network and its own egress sidecar, made for the fetch and removed after
// it. The sidecar allows the ecosystem's hosts and nothing else.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

// FetchNetworkName is the internal network a box's fetch runs on, and
// FetchProxyName is the sidecar that holds its rules.
func FetchNetworkName(box string) string { return box + "-fetch-net" }

// FetchProxyName is the name of box's fetch sidecar.
func FetchProxyName(box string) string { return box + "-fetch-proxy" }

// fetchLabels are the labels every container of box's fetch carries:
// labelFetch with the box's name. Not Label, which List takes for a box, as
// a box's sidecar does not carry it either; the fetch network carries Label
// too, as a box's network does.
func fetchLabels(box string) []string {
	return []string{"--label", labelFetch + "=" + box}
}

// FetchSidecarArgs are docker's arguments that make box's fetch sidecar: the
// image and dax under runc, as hardened as a box's sidecar, on the egress
// network and on the fetch network at ip, with rulesDir read-only, running
// dax's proxy on its address on the fetch network alone.
func FetchSidecarArgs(box, image, binary string, uid, gid int, ip, rulesDir string) []string {
	argv := []string{"run", "-d", "--init", "--name", FetchProxyName(box)}
	argv = append(argv, fetchLabels(box)...)
	return append(argv,
		"--runtime", ProxyRuntime,
		"--user", strconv.Itoa(uid)+":"+strconv.Itoa(gid),
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--memory", "128m", "--memory-swap", "128m",
		"--pids-limit", "64",
		"--network", "name="+EgressNetwork,
		"--network", "name="+FetchNetworkName(box)+",ip="+ip,
		"-v", binary+":"+Binary+":ro",
		"-v", rulesDir+":"+RulesMount+":ro",
		image,
		Binary, "box", "proxy", "--listen", ip+":"+ProxyPort, "--rules", RulesMount+"/"+RulesFile,
	)
}

// upFetch makes box m's fetch network and its sidecar, which takes requests
// to the hosts in rulesDir's rules file: hosts, each with any port cut off.
// It returns the sidecar's address on the fetch network. Once the network
// is made, an error takes what the fetch made down again with downFetch.
func (c *Client) upFetch(ctx context.Context, m Manifest, hosts []string, rulesDir string) (string, error) {
	if err := c.egressNetwork(ctx); err != nil {
		return "", err
	}
	ip, err := c.fetchUp(ctx, m, hosts, rulesDir)
	if err != nil {
		// The clean-up runs after a cancel too, so its context is not the cancelled one.
		if _, downErr := c.downFetch(context.WithoutCancel(ctx), m.Box); downErr != nil {
			err = errors.Join(err, downErr)
		}
		return "", err
	}
	return ip, nil
}

// fetchUp is upFetch's work: the network, the rules, the sidecar, and its
// answer to a check.
func (c *Client) fetchUp(ctx context.Context, m Manifest, hosts []string, rulesDir string) (string, error) {
	ip, err := c.internalNetwork(ctx, FetchNetworkName(m.Box), append([]string{"--label", Label + "=1"}, fetchLabels(m.Box)...))
	if err != nil {
		return "", fmt.Errorf("box %s: fetch network: %w", m.Box, err)
	}
	rules := Rules{Internet: InternetAllow, Allow: fetchRuleHosts(hosts)}
	if err := WriteRules(filepath.Join(rulesDir, RulesFile), rules); err != nil {
		return "", fmt.Errorf("box %s: fetch rules: %w", m.Box, err)
	}
	args := FetchSidecarArgs(m.Box, m.Image, m.Binary, m.UID, m.GID, ip, rulesDir)
	if _, err := c.Runner.Docker(ctx, args...); err != nil {
		return "", fmt.Errorf("box %s: fetch sidecar: %w", m.Box, err)
	}
	// proxy --check retries for a few seconds while the sidecar starts, so
	// it is asked once.
	if _, err := c.Runner.Docker(ctx, "exec", FetchProxyName(m.Box), Binary, "box", "proxy", "--check", ip+":"+ProxyPort); err != nil {
		logs, _ := c.Runner.Docker(ctx, "logs", "--tail", "20", FetchProxyName(m.Box))
		return "", fmt.Errorf("box %s: its fetch sidecar %s does not answer (%w): %s", m.Box, FetchProxyName(m.Box), err, strings.TrimSpace(string(logs)))
	}
	return ip, nil
}

// fetchRuleHosts is hosts as the rules take them: each with any port cut
// off, duplicates dropped, the order kept.
func fetchRuleHosts(hosts []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, h := range hosts {
		if host, _, err := net.SplitHostPort(h); err == nil {
			h = host
		}
		if seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	return out
}

// downFetch removes what box name's fetch left: its containers, then its
// networks, each found by the fetch's label. A container or network already
// gone is no error. It reports whether it removed anything.
func (c *Client) downFetch(ctx context.Context, name string) (bool, error) {
	filter := "label=" + labelFetch + "=" + name
	var (
		removed bool
		errs    []error
	)
	ids, err := c.Runner.Docker(ctx, "ps", "-aq", "--filter", filter)
	if err != nil {
		errs = append(errs, err)
	}
	for _, id := range lines(ids) {
		removed = true
		if _, err := c.Runner.Docker(ctx, "rm", "-f", id); err != nil && !missingObject(err) {
			errs = append(errs, err)
		}
	}
	nws, err := c.Runner.Docker(ctx, "network", "ls", "-q", "--filter", filter)
	if err != nil {
		errs = append(errs, err)
	}
	for _, nw := range lines(nws) {
		removed = true
		if _, err := c.Runner.Docker(ctx, "network", "rm", nw); err != nil && !missingObject(err) {
			errs = append(errs, err)
		}
	}
	return removed, errors.Join(errs...)
}

// missingObject reports whether docker's error says that a container or a
// network is not there.
func missingObject(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "No such") || strings.Contains(msg, "not found")
}
