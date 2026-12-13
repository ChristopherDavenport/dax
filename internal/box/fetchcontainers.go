package box

// This file runs a fetch's two containers, which the daemon starts. The
// download runs an entry's commands in a scratch copy of the repository, on
// the fetch's own network and egress sidecar, which allow only the entry's
// hosts. The ingest copies the staging caches the download left into the
// box's cache volumes, with no network. Neither mounts the clone, the box's
// mounts or its caches: each sees only the host directories named here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The paths a fetch's containers see.
const (
	fetchScratch = "/dax/scratch"
	fetchStaging = "/dax/staging"
	fetchOut     = "/dax/out"
)

// The files fetch-run writes into the out directory, and the most of each the
// daemon reads: the result's size is fixed by what fetch-run writes, so a
// larger one is refused, and the output keeps its last bytes.
const (
	fetchResultName  = "result.json"
	fetchOutputName  = "output.txt"
	fetchResultLimit = 64 << 10
	fetchOutputLimit = 64 << 10
)

// Download is one fetch's download: the box's manifest, the host directories
// and what runs.
type Download struct {
	Manifest Manifest // the box's (Box, Image, Runtime, UID, GID, Binary)
	Scratch  string   // host dir holding the snapshot copy; mounted rw at /dax/scratch
	Staging  string   // host dir, empty, one subdir per cache name made by the caller; mounted rw at /dax/staging
	Out      string   // host dir for plan.json and result.json; mounted rw at /dax/out
	Dir      string   // the dir the commands run in, relative to Scratch ("" or "." for its root), slash separated
	Fetch    Fetch    // the entry's fetch section
	Add      []string
}

// DownloadResult is how a download's commands ended, and the last of the
// output they wrote, at most fetchOutputLimit bytes.
type DownloadResult struct {
	Run    FetchRunResult
	Output []byte
}

// RunDownload runs d's commands in its container, on the fetch's network
// and sidecar, which are made for it and removed after it whatever happened.
// The container runs detached with no log, so its output reaches the daemon
// only through the output file. The commands ending in failure is a result.
// An error means the container could not run, or left no result.
func (c *Client) RunDownload(ctx context.Context, d Download) (res DownloadResult, err error) {
	cmds, err := checkDownload(d)
	if err != nil {
		return DownloadResult{}, err
	}
	m := d.Manifest
	rel := d.Dir
	if rel == "" {
		rel = "."
	}
	plan := FetchPlan{Dir: path.Join(fetchScratch, rel), Env: d.Fetch.Environ(fetchStaging), Commands: cmds}
	data, err := json.Marshal(plan)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("box %s: fetch plan: %w", m.Box, err)
	}
	if err := writeFileAtomic(filepath.Join(d.Out, "plan.json"), append(data, '\n')); err != nil {
		return DownloadResult{}, fmt.Errorf("box %s: fetch plan: %w", m.Box, err)
	}
	// A result or output left by an earlier run in the directory would pass for this one.
	for _, name := range []string{fetchResultName, fetchOutputName} {
		if err := os.Remove(filepath.Join(d.Out, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return DownloadResult{}, fmt.Errorf("box %s: fetch %s: %w", m.Box, name, err)
		}
	}
	// The rules live in the box's state directory, which the download
	// container does not mount: in Out, which it writes, its commands could
	// rewrite the hosts their own sidecar allows.
	state, err := c.stateDir(m.Box)
	if err != nil {
		return DownloadResult{}, err
	}
	rules := filepath.Join(state, "fetch-rules")
	if strings.ContainsAny(rules, ":,") {
		return DownloadResult{}, fmt.Errorf("box %s: fetch rules %s: a path with a colon or a comma cannot be mounted", m.Box, rules)
	}
	ip, err := c.upFetch(ctx, m, d.Fetch.Hosts, rules)
	if err != nil {
		return DownloadResult{}, err
	}
	defer func() {
		// The cleanup runs after a cancel too, so its context is not the cancelled one.
		if _, downErr := c.downFetch(context.WithoutCancel(ctx), m.Box); downErr != nil {
			err = errors.Join(err, fmt.Errorf("box %s: fetch cleanup: %w", m.Box, downErr))
		}
	}()
	id, runErr := c.runFetchContainer(ctx, downloadArgv(m, ip, d))
	if runErr == nil {
		runErr = c.waitDownload(ctx, id)
	}
	run, readErr := readFetchResult(d.Out)
	if readErr != nil {
		if runErr != nil {
			return DownloadResult{}, fmt.Errorf("box %s: fetch download: %w; and no result: %w", m.Box, runErr, readErr)
		}
		return DownloadResult{}, fmt.Errorf("box %s: fetch result: %w", m.Box, readErr)
	}
	output, err := readFetchOutput(d.Out)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("box %s: fetch output: %w", m.Box, err)
	}
	return DownloadResult{Run: run, Output: output}, nil
}

// waitDownload waits for the detached download container whose id docker
// printed to exit, and is the error of its run: no id, a wait that failed, or
// an exit other than 0. A download that exits otherwise still leaves its
// result when fetch-run got to write one, which the caller reads.
func (c *Client) waitDownload(ctx context.Context, id []byte) error {
	name := strings.TrimSpace(string(id))
	if name == "" {
		return errors.New("docker printed no container id")
	}
	code, err := c.runFetchContainer(ctx, []string{"wait", name})
	if err != nil {
		return err
	}
	if exit := strings.TrimSpace(string(code)); exit != "0" {
		return fmt.Errorf("the container exited %q", exit)
	}
	return nil
}

// checkDownload is the error d's arguments make, if any, and the commands d
// runs otherwise.
func checkDownload(d Download) ([][]string, error) {
	m := d.Manifest
	if m.Box == "" || m.Image == "" || m.Runtime == "" || m.Binary == "" {
		return nil, fmt.Errorf("box %s: a fetch needs the box's name, image, runtime and dax binary", m.Box)
	}
	for _, dir := range []struct{ what, path string }{{"scratch", d.Scratch}, {"staging", d.Staging}, {"out", d.Out}} {
		if err := checkFetchDir(dir.what, dir.path); err != nil {
			return nil, err
		}
	}
	rel := d.Dir
	if rel == "" {
		rel = "."
	}
	if path.IsAbs(rel) || path.Clean(rel) != rel || slices.Contains(strings.Split(rel, "/"), "..") {
		return nil, fmt.Errorf("box %s: fetch dir %q: want a clean path inside the scratch copy, relative to its root", m.Box, d.Dir)
	}
	cmds := d.Fetch.Commands(d.Add)
	if len(cmds) == 0 {
		return nil, fmt.Errorf("box %s: no command of the entry runs with this add", m.Box)
	}
	return cmds, nil
}

// checkFetchDir is the error for a host directory a fetch container mounts:
// it is absolute, has no colon or comma docker's -v would split on, and exists.
func checkFetchDir(what, p string) error {
	if !filepath.IsAbs(p) {
		return fmt.Errorf("box: fetch %s %q: want an absolute directory", what, p)
	}
	if strings.ContainsAny(p, ":,") {
		return fmt.Errorf("box: fetch %s %s: a path with a colon or a comma cannot be mounted", what, p)
	}
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return fmt.Errorf("box: fetch %s %s: want an existing directory", what, p)
	}
	return nil
}

// fetchArgs are the arguments every fetch container shares, after `run` and
// lead, the flags its own kind gives: it runs as the box's user with no
// capability and a read-only root with memory for /tmp and the home, and
// carries the fetch labels.
func fetchArgs(m Manifest, lead ...string) []string {
	argv := append([]string{"run"}, lead...)
	return append(argv,
		"--runtime", m.Runtime,
		"--user", strconv.Itoa(m.UID)+":"+strconv.Itoa(m.GID),
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only",
		"--tmpfs", "/tmp:exec", "--tmpfs", Home+":exec,mode=1777",
		"-e", "HOME="+Home,
		"--label", labelFetch+"="+m.Box,
	)
}

// downloadArgv is docker's arguments for d's download container: detached,
// with no log, so its output is read from the output file and not docker's
// stdout; on the fetch network, its proxy at ip, with the scratch copy, the
// staging directory and the out directory, and dax at Binary, running
// fetch-run, with the memory bound the box has. Nothing else is mounted.
func downloadArgv(m Manifest, ip string, d Download) []string {
	proxy := "http://" + ip + ":" + ProxyPort
	argv := append(fetchArgs(m, "-d", "--log-driver", "none"),
		"-e", "HTTP_PROXY="+proxy, "-e", "HTTPS_PROXY="+proxy,
		"-e", "http_proxy="+proxy, "-e", "https_proxy="+proxy,
		"-e", "NO_PROXY=localhost,127.0.0.1", "-e", "no_proxy=localhost,127.0.0.1",
		"-e", "NODE_USE_ENV_PROXY=1",
		"--network", FetchNetworkName(m.Box),
	)
	if isKata(m.Runtime) {
		// As the box's own containers under Kata: every CPU.
		argv = append(argv, cpuArgs(m.Runtime, 0)...)
	}
	if m.Memory != "" {
		argv = append(argv, memArgs(m.Runtime, m.Memory)...)
	}
	argv = append(argv, "--pids-limit", "1024")
	if !hostKernel(m.Runtime) {
		argv = append(argv, "--ulimit", "nproc=1024:1024")
	}
	return append(argv,
		"-v", d.Scratch+":"+fetchScratch,
		"-v", d.Staging+":"+fetchStaging,
		"-v", d.Out+":"+fetchOut,
		"-v", m.Binary+":"+Binary+":ro",
		m.Image, Binary, "box", "fetch-run",
		"--plan", fetchOut+"/plan.json", "--result", fetchOut+"/"+fetchResultName, "--output", fetchOut+"/"+fetchOutputName,
	)
}

// runFetchContainer runs argv through the test's runFetch when it is set,
// else through docker, and returns the container's stdout.
func (c *Client) runFetchContainer(ctx context.Context, argv []string) ([]byte, error) {
	if c.runFetch != nil {
		return c.runFetch(ctx, argv)
	}
	return c.Runner.Docker(ctx, argv...)
}

// readFetchResult reads the result fetch-run wrote into out, the download's
// out directory, through readOutFile. A result larger than fetchResultLimit
// is refused.
func readFetchResult(out string) (FetchRunResult, error) {
	data, size, err := readOutFile(out, fetchResultName, fetchResultLimit)
	if err != nil {
		return FetchRunResult{}, err
	}
	if size > fetchResultLimit {
		return FetchRunResult{}, fmt.Errorf("its result: %d bytes, more than %d", size, fetchResultLimit)
	}
	var r FetchRunResult
	if err := json.Unmarshal(data, &r); err != nil {
		return FetchRunResult{}, fmt.Errorf("its result: %w", err)
	}
	return r, nil
}

// readFetchOutput is the last fetchOutputLimit bytes of the output fetch-run
// wrote into out, through readOutFile. An output that was never written is
// empty, as the result is what says whether the download ran.
func readFetchOutput(out string) ([]byte, error) {
	data, _, err := readOutFile(out, fetchOutputName, fetchOutputLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// readOutFile reads the regular file name directly in dir, a directory the
// fetch's download container writes, through an os.Root over dir. That
// container controls the file, so a link, a FIFO or a device is refused: the
// check is made on the link itself, and again on the open file, and the open
// does not block on a FIFO. It returns the last limit bytes of the file and
// the file's whole size.
func readOutFile(dir, name string, limit int64) ([]byte, int64, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file, but a link, a FIFO or a device", name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	// The name may have been replaced between the check and the open.
	fi, err = f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file, but a link, a FIFO or a device", name)
	}
	size := fi.Size()
	if _, err := f.Seek(max(0, size-limit), io.SeekStart); err != nil {
		return nil, 0, err
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	return data, size, err
}

// IngestRun is one ecosystem's ingest: the box's manifest, the staging
// directory the download filled, the directory for ingest.json and the
// replace patterns of each cache.
type IngestRun struct {
	Manifest Manifest
	Eco      string              // the ecosystem fetched
	Staging  string              // the host staging dir the download filled; mounted ro at /dax/staging
	Out      string              // host dir for ingest.json; mounted read-only at /dax/out
	Replace  map[string][]string // cache name -> replace patterns (the entry's Cache.Replace)
}

// RunIngest copies each staging cache of in.Eco that the download left into
// the box's cache of the same name, in a container with no network. A cache
// the download did not leave is not copied. The entry's Fetch.Ingest commands
// are not run here; the fetch's driver (box_fetch) runs them later.
func (c *Client) RunIngest(ctx context.Context, in IngestRun) (IngestResult, error) {
	m := in.Manifest
	if m.Box == "" || m.Image == "" || m.Runtime == "" || m.Binary == "" {
		return IngestResult{}, fmt.Errorf("box %s: an ingest needs the box's name, image, runtime and dax binary", m.Box)
	}
	if err := checkFetchDir("staging", in.Staging); err != nil {
		return IngestResult{}, err
	}
	if err := checkFetchDir("out", in.Out); err != nil {
		return IngestResult{}, err
	}
	var (
		plan   IngestPlan
		mounts []Mount
	)
	for _, bc := range m.Caches {
		if bc.Eco != in.Eco {
			continue
		}
		if _, err := os.Stat(filepath.Join(in.Staging, bc.Name)); err != nil {
			continue
		}
		plan.Caches = append(plan.Caches, IngestCache{
			From:    path.Join(fetchStaging, bc.Name),
			To:      bc.At,
			Replace: append([]string{}, in.Replace[bc.Name]...),
		})
		mounts = append(mounts, Mount{Volume: true, Source: bc.Volume, Target: bc.At})
	}
	if len(plan.Caches) == 0 {
		return IngestResult{}, nil
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return IngestResult{}, fmt.Errorf("box %s: ingest plan: %w", m.Box, err)
	}
	if err := writeFileAtomic(filepath.Join(in.Out, "ingest.json"), append(data, '\n')); err != nil {
		return IngestResult{}, fmt.Errorf("box %s: ingest plan: %w", m.Box, err)
	}
	out, err := c.runFetchContainer(ctx, ingestArgv(m, in.Staging, in.Out, mounts))
	if err != nil {
		return IngestResult{}, fmt.Errorf("box %s: ingest: %w", m.Box, err)
	}
	ls := lines(out)
	if len(ls) == 0 {
		return IngestResult{}, fmt.Errorf("box %s: ingest: no result on its output", m.Box)
	}
	var res IngestResult
	if err := json.Unmarshal([]byte(ls[len(ls)-1]), &res); err != nil {
		return IngestResult{}, fmt.Errorf("box %s: ingest result: %w", m.Box, err)
	}
	return res, nil
}

// ingestArgv is docker's arguments for the ingest container: no network, the
// box's caches as volumes at their paths, the staging directory read-only,
// the out directory, and dax at Binary, running ingest, with the memory bound
// the box has.
func ingestArgv(m Manifest, staging, out string, mounts []Mount) []string {
	argv := append(fetchArgs(m, "--rm"), "--network", "none")
	if isKata(m.Runtime) {
		argv = append(argv, cpuArgs(m.Runtime, 0)...)
	}
	if m.Memory != "" {
		argv = append(argv, memArgs(m.Runtime, m.Memory)...)
	}
	argv = append(argv, mountArgs(mounts)...)
	return append(argv,
		"-v", staging+":"+fetchStaging+":ro",
		"-v", out+":"+fetchOut+":ro",
		"-v", m.Binary+":"+Binary+":ro",
		m.Image, Binary, "box", "ingest", "--plan", fetchOut+"/ingest.json",
	)
}
