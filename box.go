package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// checkWorkdir refuses to mount your home directory or anything that contains
// it (incl. /), and anything that would let the sandbox edit its own config.
// Symlinks are resolved first, so a path like /var/home is refused too on
// systems where /home links to it.
func checkWorkdir(c config) error {
	dir, configDir := resolvePath(c.Workdir), resolvePath(c.ConfigDir)
	if contains(dir, resolvePath(c.Home)) {
		return fmt.Errorf("refusing to mount %s (it contains your home directory)", c.Workdir)
	}
	if contains(dir, configDir) || contains(configDir, dir) {
		return fmt.Errorf("refusing to mount %s (it would give the sandbox access to its own config in %s)", c.Workdir, c.ConfigDir)
	}
	// The config files can be symlinks too, e.g. into a dotfiles repository.
	for _, name := range configNames() {
		if file := resolvePath(filepath.Join(c.ConfigDir, name)); contains(dir, file) {
			return fmt.Errorf("refusing to mount %s (it contains the sandbox's config file %s)", c.Workdir, file)
		}
	}
	return nil
}

// contains reports whether path is dir or inside it. Both have to be resolved.
func contains(dir, path string) bool {
	return strings.HasPrefix(path+"/", strings.TrimSuffix(dir, "/")+"/")
}

// resolvePath returns p with all symlinks resolved, or just cleaned if it
// can't be resolved (e.g. because it doesn't exist).
func resolvePath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// boxArgs returns the `podman run` options shared by every sandbox container.
func boxArgs(c config) []string {
	args := []string{
		"--hostname", "claude-sandbox",
		"--userns=keep-id",
		"--cap-drop=all",
		"--security-opt", "no-new-privileges",
		"--security-opt", "label=disable",
		"--init",
		"--tz=local",
		"-e", "HOME=" + c.Home,
		"-e", "TERM=" + envOr("TERM", "xterm-256color"),
		"-e", "COLORTERM=" + os.Getenv("COLORTERM"),
		// Not CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC or DISABLE_TELEMETRY:
		// they also turn off feature-flag fetching, which hides commands
		// such as /usage.
		"-e", "DISABLE_ERROR_REPORTING=1",
		"-v", c.BoxHome + ":" + c.Home,
		"-w", c.Workdir,
	}
	args = append(args, c.WorkdirArgs...)
	args = append(args, networkArgs(c.Options)...)
	return append(args, c.Extra...)
}

// networkArgs returns the podman options that connect the sandbox to the
// internal network and the proxy or, without the firewall, to podman's default
// network.
func networkArgs(opts options) []string {
	if opts.NoFirewall {
		// By default, podman copies the host's proxy variables.
		return []string{"--network", "podman", "--http-proxy=false"}
	}
	return []string{
		"--network", netName,
		"-e", "HTTPS_PROXY=" + proxyURL, "-e", "https_proxy=" + proxyURL,
		"-e", "HTTP_PROXY=" + proxyURL, "-e", "http_proxy=" + proxyURL,
		"-e", "NO_PROXY=localhost,127.0.0.1", "-e", "no_proxy=localhost,127.0.0.1",
	}
}

// optionArgs returns the podman options that --gpu and --display add.
func optionArgs(opts options) ([]string, error) {
	var args []string
	if opts.GPU {
		gpu, err := gpuArgs()
		if err != nil {
			return nil, err
		}
		args = append(args, gpu...)
	}
	if opts.Display {
		display, err := waylandArgs()
		if err != nil {
			return nil, err
		}
		args = append(args, display...)
	}
	return args, nil
}

// gpuArgs returns the podman options that pass the host's GPUs through.
func gpuArgs() ([]string, error) {
	if _, err := os.Stat("/dev/nvidiactl"); err == nil {
		// NVIDIA's libraries must match the host's kernel module, so they
		// come from the host through CDI, along with the devices.
		return []string{"--device", "nvidia.com/gpu=all"}, nil
	}
	var args []string
	// /dev/dri for graphics (Mesa), /dev/kfd for AMD compute (ROCm).
	for _, dev := range []string{"/dev/dri", "/dev/kfd"} {
		if _, err := os.Stat(dev); err == nil {
			args = append(args, "--device", dev)
		}
	}
	if args == nil {
		return nil, errors.New("--gpu: no GPU found (there is no /dev/dri)")
	}
	return args, nil
}

// waylandArgs returns the podman options that share the host's Wayland
// display: its socket, in a runtime directory of the sandbox's own. X11 is
// left out on purpose, since any X11 client can snoop on and type into every
// other X11 window.
func waylandArgs() ([]string, error) {
	socket := os.Getenv("WAYLAND_DISPLAY")
	if socket == "" {
		return nil, errors.New("--display: WAYLAND_DISPLAY is not set (only Wayland is supported)")
	}
	if !filepath.IsAbs(socket) {
		socket = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), socket)
	}
	if fi, err := os.Stat(socket); err != nil || fi.Mode()&os.ModeSocket == 0 {
		return nil, fmt.Errorf("--display: no Wayland socket at %s", socket)
	}
	// The runtime directory is a tmpfs owned by you (U=true), as apps write
	// there too; podman would create a root-owned one for the socket alone.
	runtimeDir := fmt.Sprintf("/run/user/%d", os.Getuid())
	return []string{
		"--mount", "type=tmpfs,destination=" + runtimeDir + ",tmpfs-mode=0700,U=true",
		"-v", socket + ":" + runtimeDir + "/wayland-0",
		"-e", "XDG_RUNTIME_DIR=" + runtimeDir,
		"-e", "WAYLAND_DISPLAY=wayland-0",
		"-e", "XDG_SESSION_TYPE=wayland",
	}, nil
}

// execBox replaces this process with a sandbox container running command.
func execBox(c config, command []string) error {
	args := []string{"run", "--rm", "-i"}
	if isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		args = append(args, "-t")
	}
	args = append(args, boxArgs(c)...)
	args = append(args, boxImage.Name)
	return execCommand(c.Stage.command(append(args, command...)...))
}

// isTerminal reports whether f is a terminal (strictly, a character device).
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// ---------------------------------------------------------------------------
// claude-sandbox test
// ---------------------------------------------------------------------------

// selfTest starts a sandbox container and checks its network isolation from
// inside it or, without the firewall, that it has network access.
func selfTest(c config) error {
	// The container sleeps for a limited time, so --rm cleans it up even if
	// claude-sandbox is interrupted before its own cleanup runs.
	args := append([]string{"run", "-d", "--rm"}, boxArgs(c)...)
	out, err := commandOutput(c.Stage.command(append(args, boxImage.Name, "sleep", "120")...))
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(out))
	defer podmanOutput("rm", "-f", "-t", "0", id)

	curl := func(args ...string) []string {
		return append([]string{"curl", "-sS", "--max-time", "10", "-o", "/dev/null"}, args...)
	}
	type check struct {
		wantReachable bool
		desc          string
		cmd           []string
	}
	dns := []string{"timeout", "10", "getent", "hosts", "example.com"}
	checks := []check{
		{true, "api.anthropic.com through the proxy", curl("https://api.anthropic.com")},
		{false, "example.com through the proxy", curl("https://example.com")},
		{false, "example.com directly, bypassing the proxy", curl("--noproxy", "*", "https://example.com")},
		// --fail, or curl counts the proxy's own 403 "Filtered" page as a success.
		{false, "plain HTTP through the proxy", curl("--fail", "http://api.anthropic.com")},
		{false, "DNS lookup of example.com", dns},
	}
	if c.Options.NoFirewall {
		checks = []check{
			{true, "api.anthropic.com directly", curl("https://api.anthropic.com")},
			{true, "example.com directly", curl("https://example.com")},
			{true, "DNS lookup of example.com", dns},
		}
	}

	failed := 0
	for _, check := range checks {
		reachable := podmanSucceeds(append([]string{"exec", id}, check.cmd...)...)
		result, got := "PASS", "blocked"
		if reachable {
			got = "reachable"
		}
		if reachable != check.wantReachable {
			result = "FAIL"
			failed++
		}
		fmt.Printf("%s  %-9s  %s\n", result, got, check.desc)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d checks failed", failed, len(checks))
	}
	return nil
}
