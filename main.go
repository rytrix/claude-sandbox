// claude-sandbox runs Claude Code in a rootless Podman sandbox.
//
//   - Only the current directory is mounted (at the same path).
//   - The container gets its own persistent home; your real home is never mounted.
//   - The container has no direct network access and no DNS. All traffic goes
//     through a small proxy container that only allows the domains in the allowlist.
//
// Usage:
//
//	claude-sandbox                        open a bash shell in the sandbox in $PWD
//	claude-sandbox shell [bash args...]   the same, with arguments for bash
//	claude-sandbox build                  rebuild both images, e.g. to update Claude Code
//	claude-sandbox logs                   follow the proxy log (shows refused domains)
//	claude-sandbox test                   check that the network isolation works
//	claude-sandbox clean                  remove the containers, network and images
//	claude-sandbox help                   show this help
//
// Options, given before the command (e.g. claude-sandbox --gpu --display shell).
// They override settings.conf; each has a --no- form that turns it off:
//
//	--gpu       pass the host's GPU through (/dev/dri, or NVIDIA's through CDI)
//	--display   let apps in the sandbox open windows on your Wayland desktop
//	--firewall  only allow HTTPS to the domains in the allowlist (the default)
//
// Config:  ~/.config/claude-sandbox (settings.conf, allowlist, Containerfiles, ...),
//
//	created with the defaults embedded from config/ in this repository.
//	After editing it, the images are rebuilt and the proxy restarted as
//	needed on the next run.
//
// Home:    ~/.local/share/claude-sandbox/home
//
// Install: go build -o ~/.local/bin/claude-sandbox .

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const (
	proxyName = "claude-sandbox-proxy"
	netName   = "claude-sandbox-net"
	subnet    = "10.89.77.0/24"
	proxyIP   = "10.89.77.2" // fixed address of the proxy on the sandbox network
	proxyURL  = "http://" + proxyIP + ":8888"
)

type config struct {
	Home      string   // your real home directory (never mounted)
	BoxHome   string   // the sandbox's persistent home, mounted at Home
	Workdir   string   // the current directory, mounted at the same path
	ConfigDir string   // where the config files are (never mounted)
	Extra     []string // podman options for what --gpu and --display share

	WorkdirArgs []string // podman options that mount Workdir
	Stage       *stage   // set if Workdir is on a FUSE mount (see fuse.go)

	Options options           // from settings.conf and the flags
	Files   map[string][]byte // the config files, rendered
}

func loadConfig() (config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return config{}, err
	}
	workdir, err := os.Getwd()
	if err != nil {
		return config{}, err
	}
	dataHome := envOr("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))

	// Absolute, so that checkWorkdir can compare it.
	configHome, err := filepath.Abs(envOr("XDG_CONFIG_HOME", filepath.Join(home, ".config")))
	if err != nil {
		return config{}, err
	}

	c := config{
		Home:      home,
		BoxHome:   filepath.Join(dataHome, "claude-sandbox", "home"),
		Workdir:   workdir,
		ConfigDir: filepath.Join(configHome, "claude-sandbox"),
	}
	if err := populateConfig(c.ConfigDir); err != nil {
		return config{}, err
	}
	if c.Files, err = loadFiles(c.ConfigDir); err != nil {
		return config{}, err
	}
	c.Options, err = parseSettings(filepath.Join(c.ConfigDir, "settings.conf"), c.Files["settings.conf"])
	return c, err
}

// envOr returns the environment variable key, or def if it is unset or empty.
func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "claude-sandbox:", err)
		os.Exit(1)
	}
}

const usageText = `Usage:
  claude-sandbox                        open a bash shell in the sandbox in $PWD
  claude-sandbox shell [bash args...]   the same, with arguments for bash
  claude-sandbox build                  rebuild both images
  claude-sandbox logs                   follow the proxy log (shows refused domains)
  claude-sandbox test                   check that the network isolation works
  claude-sandbox clean                  remove the containers, network and images
  claude-sandbox help                   show this help

Options, given before the command (e.g. claude-sandbox --gpu --display shell).
They override settings.conf; each has a --no- form that turns it off:
  --gpu       pass the host's GPU through (/dev/dri, or NVIDIA's through CDI)
  --display   let apps in the sandbox open windows on your Wayland desktop
  --firewall  only allow HTTPS to the domains in the allowlist (the default)

Config:
  The settings, allowlist and image files are in
  $XDG_CONFIG_HOME/claude-sandbox (default ~/.config/claude-sandbox). Changes
  take effect on the next run; missing files are created with the defaults.

Info:
  Only the current directory gets mounted. The sandbox home is kept in
  $XDG_DATA_HOME/claude-sandbox/home (default ~/.local/share/claude-sandbox/home).
`

func usage() {
	fmt.Print(usageText)
}

func run(args []string) error {
	flags := args
	_, args = parseOptions(options{}, flags)
	cmd := "shell"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "help", "-h", "--help":
		usage()
		return nil
	case "shell", "build", "logs", "test", "clean":
	default:
		return fmt.Errorf("unknown command %q (see 'claude-sandbox help')", cmd)
	}

	if _, err := exec.LookPath("podman"); err != nil {
		return errors.New("podman is not installed")
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	c.Options, _ = parseOptions(c.Options, flags)

	switch cmd {
	case "build":
		for _, img := range []image{proxyImage, boxImage} {
			if err := buildImage(c, img); err != nil {
				return err
			}
		}
		stopProxy()
		fmt.Println("claude-sandbox: images built")
		return nil
	case "logs":
		return execPodman("logs", "-f", proxyName)
	case "clean":
		if err := clean(); err != nil {
			return err
		}
		fmt.Println("claude-sandbox: removed containers, network and images")
		fmt.Printf("claude-sandbox: the sandbox home (incl. your Claude Code login) was kept; to remove it too, run:\n  rm -rf %s\n", filepath.Dir(c.BoxHome))
		return nil
	}

	// The other commands all run a sandbox container in the current directory.
	if err := checkWorkdir(c); err != nil {
		return err
	}
	if c.Extra, err = optionArgs(c.Options); err != nil {
		return err
	}
	if c.Options.NoFirewall {
		fmt.Fprintln(os.Stderr, "claude-sandbox: the firewall is off, the sandbox has unrestricted network access")
	}
	if err := prepare(c); err != nil {
		return err
	}
	if c.WorkdirArgs, c.Stage, err = workdirMount(c); err != nil {
		return err
	}
	switch cmd {
	case "test":
		return selfTest(c)
	case "shell":
		var bashArgs []string
		if len(args) > 1 {
			bashArgs = args[1:]
		}
		return execBox(c, append([]string{"bash"}, bashArgs...))
	default:
		return fmt.Errorf("unimplemented command %q, this is a bug", cmd)
	}
}

// prepare makes sure the box home, the images, the network and the proxy
// exist and are up to date. Without the firewall, the network and the proxy
// aren't used.
func prepare(c config) error {
	if err := os.MkdirAll(c.BoxHome, 0o755); err != nil {
		return err
	}
	if err := ensureImage(c, boxImage); err != nil {
		return err
	}
	if c.Options.NoFirewall {
		return nil
	}
	if err := ensureImage(c, proxyImage); err != nil {
		return err
	}
	if err := ensureNetwork(); err != nil {
		return err
	}
	return ensureProxy(c)
}
