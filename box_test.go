package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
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
		{"/home/ryanx", true},
		{"/srv/project", true},
	} {
		err := checkWorkdir(config{Home: home, Workdir: tc.workdir})
		if (err == nil) != tc.ok {
			t.Errorf("checkWorkdir(%q) = %v, want ok=%v", tc.workdir, err, tc.ok)
		}
	}
}

func TestParseOptions(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		wantOpts options
		wantArgs []string
	}{
		{[]string{"shell"}, options{}, []string{"shell"}},
		{[]string{"--gpu", "shell"}, options{GPU: true}, []string{"shell"}},
		// Options after the command are left for bash.
		{[]string{"--display", "--gpu", "shell", "--gpu", "-c", "hi"}, options{GPU: true, Display: true}, []string{"shell", "--gpu", "-c", "hi"}},
		{nil, options{}, nil},
	} {
		opts, args := parseOptions(tc.args)
		if opts != tc.wantOpts || !slices.Equal(args, tc.wantArgs) {
			t.Errorf("parseOptions(%q) = %+v, %q; want %+v, %q", tc.args, opts, args, tc.wantOpts, tc.wantArgs)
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
	files, err := loadFiles()
	if err != nil {
		t.Fatal(err)
	}

	// Every file an image is built from must be embedded.
	for _, img := range []image{proxyImage, boxImage} {
		for _, name := range img.Files {
			if _, ok := files[name]; !ok {
				t.Errorf("%s: %s is not embedded", img.Name, name)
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
