package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCheckWorkdir(t *testing.T) {
	home := os.Getenv("HOME")
	if home == "" {
		t.Errorf("TestCheckWorkdir failed to get HOME")
	}
	for _, tc := range []struct {
		workdir string
		ok      bool
	}{
		{"/", false},
		{"/home", false},
		{home, false},
		{home + "/", false},
		{home + "/src/project", true},
		{home + "/.config", false},
		{home + "/.config/claude-sandbox", false},
		{home + "/.config/claude-sandbox/sub", false},
		{home + "/.config/claude-sandbox-2", true},
		{"/home/ryanx", true},
		{"/srv/project", true},
	} {
		err := checkWorkdir(config{Home: home, Workdir: tc.workdir, ConfigDir: home + "/.config/claude-sandbox"})
		if (err == nil) != tc.ok {
			t.Errorf("checkWorkdir(%q) = %v, want ok=%v", tc.workdir, err, tc.ok)
		}
	}
}

// The config must not be reachable through symlinks either.
func TestCheckWorkdirSymlinks(t *testing.T) {
	tmp := t.TempDir()
	home, dotfiles, linked := tmp+"/home", tmp+"/dotfiles", tmp+"/linked"
	configDir := home + "/.config/claude-sandbox"
	for _, dir := range []string{home + "/.config", dotfiles, linked, tmp + "/project"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The directory links to linked, and one file in it on to dotfiles.
	if err := os.Symlink(linked, configDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dotfiles+"/allowlist", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dotfiles+"/allowlist", linked+"/allowlist"); err != nil {
		t.Fatal(err)
	}
	for workdir, ok := range map[string]bool{linked: false, dotfiles: false, tmp + "/project": true} {
		err := checkWorkdir(config{Home: home, Workdir: workdir, ConfigDir: configDir})
		if (err == nil) != ok {
			t.Errorf("checkWorkdir(%q) = %v, want ok=%v", workdir, err, ok)
		}
	}
}

func TestNetworkArgs(t *testing.T) {
	// The zero value has to be the firewalled one.
	on := strings.Join(networkArgs(options{}), " ")
	if !strings.Contains(on, "--network "+netName) || !strings.Contains(on, "HTTPS_PROXY="+proxyURL) {
		t.Errorf("with the firewall: networkArgs() = %s", on)
	}
	off := strings.Join(networkArgs(options{NoFirewall: true}), " ")
	if strings.Contains(off, netName) || strings.Contains(off, proxyURL) {
		t.Errorf("without the firewall: networkArgs() = %s", off)
	}
}

func TestParseOptions(t *testing.T) {
	for _, tc := range []struct {
		settings options
		args     []string
		wantOpts options
		wantArgs []string
	}{
		{options{}, []string{"shell"}, options{}, []string{"shell"}},
		{options{}, []string{"--gpu", "shell"}, options{GPU: true}, []string{"shell"}},
		// Options after the command are left for bash.
		{options{}, []string{"--display", "--gpu", "shell", "--gpu", "-c", "hi"}, options{GPU: true, Display: true}, []string{"shell", "--gpu", "-c", "hi"}},
		{options{}, nil, options{}, nil},
		// The flags override the settings, in both directions.
		{options{GPU: true, Display: true}, []string{"--no-gpu", "shell"}, options{Display: true}, []string{"shell"}},
		{options{NoFirewall: true}, []string{"--firewall", "--no-display"}, options{}, nil},
		{options{GPU: true}, []string{"--no-firewall"}, options{GPU: true, NoFirewall: true}, nil},
	} {
		opts, args := parseOptions(tc.settings, tc.args)
		if !reflect.DeepEqual(opts, tc.wantOpts) || !slices.Equal(args, tc.wantArgs) {
			t.Errorf("parseOptions(%+v, %q) = %+v, %q; want %+v, %q", tc.settings, tc.args, opts, args, tc.wantOpts, tc.wantArgs)
		}
	}
}

func TestWaylandArgs(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "wayland-1")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("XDG_RUNTIME_DIR", dir)

	mount := fmt.Sprintf("%s:/run/user/%d/wayland-0", socket, os.Getuid())
	for _, display := range []string{"wayland-1", socket} {
		t.Setenv("WAYLAND_DISPLAY", display)
		args, err := waylandArgs()
		if err != nil || !slices.Contains(args, mount) {
			t.Errorf("WAYLAND_DISPLAY=%s: waylandArgs() = %q, %v; want it to mount %s", display, args, err, mount)
		}
	}
	for _, display := range []string{"", "wayland-9"} {
		t.Setenv("WAYLAND_DISPLAY", display)
		if args, err := waylandArgs(); err == nil {
			t.Errorf("WAYLAND_DISPLAY=%q: waylandArgs() = %q; want an error", display, args)
		}
	}
}

func TestLoadFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "claude-sandbox")
	if err := populateConfig(dir); err != nil {
		t.Fatal(err)
	}
	files, err := loadFiles(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Every file an image is built from must have a default.
	for _, img := range []image{proxyImage, boxImage} {
		for _, name := range img.Files {
			if _, ok := files[name]; !ok {
				t.Errorf("%s: %s is not a config file", img.Name, name)
			}
		}
	}
	if !slices.Contains(strings.Split(string(files["tinyproxy.conf"]), "\n"), "Allow "+subnet) {
		t.Errorf("tinyproxy.conf lacks the subnet:\n%s", files["tinyproxy.conf"])
	}

	// Changing a file changes the hash of the images built from it, only.
	proxy, box := proxyImage.Files, boxImage.Files
	before := [2]string{filesHash(files, proxy), filesHash(files, box)}
	files["allowlist"] = append(files["allowlist"], "^example\\.com:443$\n"...)
	after := [2]string{filesHash(files, proxy), filesHash(files, box)}
	if before[0] == after[0] || before[1] != after[1] {
		t.Errorf("after editing the allowlist: proxy hash %s -> %s, box hash %s -> %s; want only the proxy's to change",
			before[0], after[0], before[1], after[1])
	}
}
