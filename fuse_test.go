package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOnPrivateFuse(t *testing.T) {
	const mountinfo = `22 1 0:20 / / rw,relatime shared:1 - ext4 /dev/sda1 rw
30 22 0:40 / /home/me/remote rw,nosuid,nodev shared:2 - fuse.sshfs host:/src rw,user_id=1000,group_id=1000
31 22 0:41 / /home/me/shared rw,nosuid,nodev - fuse.sshfs host:/src rw,user_id=1000,group_id=1000,allow_other
32 22 0:42 / /home/me/with\040space rw - fuse.sshfs host:/src rw,user_id=1000,group_id=1000
33 30 0:43 / /home/me/remote/tmp rw - tmpfs tmpfs rw
34 22 0:44 / /home/me/covered rw - fuse.sshfs host:/src rw,user_id=1000,group_id=1000
35 34 0:45 / /home/me/covered rw - tmpfs tmpfs rw
`
	for path, want := range map[string]bool{
		"/home/me/remote":         true,
		"/home/me/remote/project": true,
		"/home/me/with space":     true,
		"/home/me/shared":         false,
		"/home/me/remote2":        false,
		"/home/me/remote/tmp/x":   false,
		"/home/me/covered":        false,
		"/home/me":                false,
	} {
		if got := onPrivateFuse(mountinfo, path); got != want {
			t.Errorf("onPrivateFuse(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestStageWorkdir(t *testing.T) {
	data := t.TempDir()
	c := config{Home: "/home/me", BoxHome: filepath.Join(data, "home")}
	for _, tc := range []struct {
		workdir, target string
		args            []string
	}{
		{"/home/me/src/remote", data + "/home/src/remote", nil},
		{"/mnt/nas/remote", data + "/stage/mnt/nas/remote", []string{"-v", data + "/stage/mnt/nas:/mnt/nas:ro"}},
	} {
		c.Workdir = tc.workdir
		args, s, err := stageWorkdir(c)
		if err != nil {
			t.Errorf("stageWorkdir(%q): %v", tc.workdir, err)
			continue
		}
		if s.Source != tc.workdir || s.Target != tc.target || !slices.Equal(args, tc.args) {
			t.Errorf("stageWorkdir(%q) = %q, %+v; want %q and target %s", tc.workdir, args, *s, tc.args, tc.target)
		}
		if fi, err := os.Stat(tc.target); err != nil || !fi.IsDir() {
			t.Errorf("stageWorkdir(%q) didn't create %s", tc.workdir, tc.target)
		}
	}

	// A symlink planted by the sandbox must not lead out of its home.
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(c.BoxHome, "link")); err != nil {
		t.Fatal(err)
	}
	for _, workdir := range []string{"/home/me/link", "/home/me/link/remote", "/remote"} {
		c.Workdir = workdir
		if _, s, err := stageWorkdir(c); err == nil {
			t.Errorf("stageWorkdir(%q) = %+v; want an error", workdir, *s)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) > 0 {
		t.Errorf("stageWorkdir followed a symlink out of the sandbox home: %v, %v", entries, err)
	}
}
