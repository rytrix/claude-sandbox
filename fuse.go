package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Support for working in an sshfs (or other FUSE) mount.
//
// The kernel only lets the user who mounted a FUSE filesystem into it, unless
// it was mounted with allow_other. The sandbox runs as you, so it has access,
// but the container runtime sets up its mounts as another user of the user
// namespace and fails with "permission denied" when the source of a mount is on
// such a filesystem. It never looks at what is mounted below the source,
// though, so the working directory is mounted inside a directory that isn't on
// FUSE first (the stage), and podman is given that instead. This happens in a
// mount namespace of its own, so it doesn't show up on the host.

// stage says where to mount the working directory before podman runs.
type stage struct {
	Source string // the working directory
	Target string // the empty directory it is mounted on
}

// stageScript mounts $1 on $2 and becomes the command in the other arguments.
const stageScript = `mount --bind -- "$1" "$2" && shift 2 && exec "$@"`

// command returns the command that runs podman with args, in a mount namespace
// with the stage set up if there is one.
func (s *stage) command(args ...string) []string {
	podman := append([]string{"podman"}, args...)
	if s == nil {
		return podman
	}
	return append([]string{"podman", "unshare", "unshare", "--mount",
		"sh", "-c", stageScript, "sh", s.Source, s.Target}, podman...)
}

// workdirMount returns the podman options that mount the working directory,
// and the stage they need, which is nil unless it is on a private FUSE mount.
func workdirMount(c config) ([]string, *stage, error) {
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, nil, err
	}
	if !onPrivateFuse(string(mounts), resolvePath(c.Workdir)) {
		// Podman would create the directories that lead to the mount as the
		// container's root, and apps couldn't write to e.g. ~/Documents.
		if rel, ok := belowHome(c); ok {
			if _, err := mkdirBelow(c.BoxHome, rel); err != nil {
				return nil, nil, err
			}
		}
		return []string{"-v", c.Workdir + ":" + c.Workdir}, nil, nil
	}
	return stageWorkdir(c)
}

// stageWorkdir prepares the stage for the working directory. Below your home,
// that is the sandbox home, which is mounted anyway. Elsewhere, it is a
// directory that takes the place of the working directory's parent, read-only
// so the sandbox can't tamper with it.
func stageWorkdir(c config) ([]string, *stage, error) {
	root, rel := c.BoxHome, ""
	var args []string
	if below, ok := belowHome(c); ok {
		rel = below
	} else {
		parent := filepath.Dir(c.Workdir)
		if parent == "/" {
			return nil, nil, fmt.Errorf("can't use %s: a FUSE mount (e.g. sshfs) directly below / needs the allow_other mount option", c.Workdir)
		}
		root, rel = filepath.Join(filepath.Dir(c.BoxHome), "stage", parent), filepath.Base(c.Workdir)
		args = []string{"-v", root + ":" + parent + ":ro"}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, nil, err
	}
	target, err := mkdirBelow(root, rel)
	if err != nil {
		return nil, nil, err
	}
	return args, &stage{Source: c.Workdir, Target: target}, nil
}

// belowHome returns the working directory relative to your home, if it is in it.
func belowHome(c config) (string, bool) {
	return strings.CutPrefix(c.Workdir, strings.TrimSuffix(c.Home, "/")+"/")
}

// mkdirBelow creates the directory rel below root and returns its path. It
// makes you the owner of directories on the way that podman created as the
// container's root (as it did for mounts in earlier versions). It
// refuses to follow symlinks: the sandbox can write to its home, and could use
// them to lead the mount elsewhere on the host.
func mkdirBelow(root, rel string) (string, error) {
	path := root
	for _, name := range strings.Split(rel, "/") {
		path = filepath.Join(path, name)
		if err := os.Mkdir(path, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if !fi.IsDir() {
			return "", fmt.Errorf("%s is in the way of the working directory: it is not a directory", path)
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
			// Root in podman's user namespace is you outside it.
			if _, err := podmanOutput("unshare", "chown", "-h", "0:0", "--", path); err != nil {
				return "", err
			}
		}
	}
	return path, nil
}

// mountinfoEscapes undoes the escaping of paths in /proc/self/mountinfo.
var mountinfoEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// onPrivateFuse reports whether path is on a FUSE filesystem mounted without
// allow_other, according to mountinfo (see proc_pid_mountinfo(5)).
func onPrivateFuse(mountinfo, path string) bool {
	private, longest := false, 0
	for _, line := range strings.Split(mountinfo, "\n") {
		// ID, parent, device, root, mount point, ... - type, source, options
		mount, super, ok := strings.Cut(line, " - ")
		m, s := strings.Fields(mount), strings.Fields(super)
		if !ok || len(m) < 5 || len(s) < 3 {
			continue
		}
		point := mountinfoEscapes.Replace(m[4])
		if !strings.HasPrefix(path+"/", strings.TrimSuffix(point, "/")+"/") {
			continue
		}
		// The innermost mount counts; of several on one point, the last.
		if len(point) >= longest {
			longest = len(point)
			isFuse := s[0] == "fuse" || s[0] == "fuseblk" || strings.HasPrefix(s[0], "fuse.")
			private = isFuse && !strings.Contains(","+s[2]+",", ",allow_other,")
		}
	}
	return private
}
