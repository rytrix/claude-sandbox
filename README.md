# claude-sandbox

`claude-sandbox` runs [Claude Code](https://claude.com/claude-code) inside a rootless
Podman sandbox, so it can work on a project without access to the rest of your
machine or the open internet.

- **Only the current directory is mounted**, at the same path as on the host.
  Running it in your home directory, or any directory that contains it
  (including `/`), is refused, and so is any directory that would give the
  sandbox access to its own configuration.
- **Your real home is never mounted.** The sandbox gets its own persistent home
  at `~/.local/share/claude-sandbox/home` (or `$XDG_DATA_HOME/claude-sandbox/home`), so
  Claude Code's login and settings survive between runs.
- **No direct network access and no DNS.** The sandbox container sits on an
  internal Podman network. Its only way out is a small
  [tinyproxy](https://tinyproxy.github.io/) container that allows HTTPS to the
  domains in an allowlist and refuses everything else, including all plain HTTP.
- **Reduced privileges.** The container drops all capabilities, runs with
  `no-new-privileges`, and maps your user ID into the container
  (`--userns=keep-id`), so files it creates belong to you.

## How it works

```
┌─────────────── claude-sandbox-net (internal, no DNS) ───────────────┐
│                                                                     │
│  claude-sandbox container ──HTTPS_PROXY──▶ claude-sandbox-proxy ────┼──▶ internet
│  (Claude Code, $PWD mounted)               10.89.77.2:8888          │    (allowlisted
│                                            (tinyproxy)              │     hosts only)
└─────────────────────────────────────────────────────────────────────┘
```

The proxy is the only container on both the internal sandbox network and
Podman's default network. It resolves host names itself and only opens
`CONNECT` tunnels to port 443 on hosts that match the allowlist.

Both images are built from the files in [`config/`](config/), which are
embedded into the `claude-sandbox` binary and copied to `~/.config/claude-sandbox`
on the first run. Each image and the proxy container are labelled with a hash of
the files they were built from; when you change your copies, the affected image
is rebuilt and the proxy restarted on the next run.

## Requirements

- Linux with [Podman](https://podman.io/) (rootless)
- Go 1.22 or later to build

## Install

```sh
go build -o ~/.local/bin/claude-sandbox .
```

Make sure `~/.local/bin` is on your `PATH`. The images are built automatically
the first time you run `claude-sandbox`.

## Usage

Run it from the project directory you want to work on. It opens a bash shell
in the sandbox, where you start Claude Code (or any other tool you've installed):

```sh
cd ~/src/my-project
claude-sandbox                  # open a shell in the sandbox
claude-sandbox shell -c claude  # or run one command in it
```

| Command                        | Description                                              |
| ------------------------------ | -------------------------------------------------------- |
| `claude-sandbox`               | Open a bash shell in the sandbox in the current directory |
| `claude-sandbox shell [args]`  | The same, with arguments for bash                        |
| `claude-sandbox build`         | Rebuild both images, e.g. to update Claude Code          |
| `claude-sandbox logs`          | Follow the proxy log (shows refused domains)             |
| `claude-sandbox test`          | Check that the network isolation works                   |
| `claude-sandbox clean`         | Remove the containers, network and images                |
| `claude-sandbox help`          | Show the usage                                           |

Tools you install as a user (e.g. with Claude Code's native installer) live
in the sandbox home, so they survive image rebuilds and can update themselves,
as long as the hosts they update from are in the allowlist (for Claude Code,
`downloads.claude.ai`).

### GPU and windows

The sandbox has no GPU and no display by default. Two options, given before
the command, add them (to always have them, see [Settings](#settings)):

```sh
claude-sandbox --gpu --display
```

| Option      | Description                                                                |
| ----------- | -------------------------------------------------------------------------- |
| `--gpu`     | Pass the host's GPU through (`/dev/dri`, plus `/dev/kfd` for AMD compute)  |
| `--display` | Let apps in the sandbox open windows on your Wayland desktop               |

The image includes Mesa's OpenGL and Vulkan drivers for AMD and Intel GPUs. To
check that it all works, list the GPU, then open a spinning cube:

```sh
claude-sandbox --gpu shell -c 'vulkaninfo --summary'
claude-sandbox --gpu --display shell -c 'vkcube --wsi wayland'
```

On NVIDIA, the driver's libraries have to match the host's kernel module, so
they come from the host through
[CDI](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/cdi-support.html)
instead. Install `nvidia-container-toolkit` and generate its CDI spec (again
after driver updates):

```sh
sudo nvidia-ctk cdi generate --output=/etc/cdi/nvidia.yaml
```

`--display` only supports Wayland. Any X11 client can read the keystrokes of,
and type into, every other X11 window, which would make escaping the sandbox
easy. Apps that can use either need to use Wayland: in the sandbox,
`WAYLAND_DISPLAY` is set and `DISPLAY` is not.

Both options give up some isolation, so only use them when you need them:

- With `--display`, apps in the sandbox can read and change your clipboard.
  Compositors that offer privileged protocols to every app, such as Sway and
  Hyprland, also let them capture the screen and type into other windows,
  including a terminal outside the sandbox.
- With `--gpu`, the sandbox can reach the GPU driver in your kernel, a large
  attack surface.

### Remote projects with sshfs

To work on files on another machine, mount them on the host with
[sshfs](https://github.com/libfuse/sshfs) and run `claude-sandbox` in the mount, or
in any directory in it:

```sh
mkdir -p ~/remote/my-project
sshfs me@server:src/my-project ~/remote/my-project
cd ~/remote/my-project
claude-sandbox
```

SSH runs on the host only: the sandbox sees the files, but not your SSH keys,
and can't connect to the server itself. Commands also run in the sandbox, not on
the server. A directory with sshfs mounts somewhere inside it works too, as long
as they are mounted before the sandbox starts.

No mount options are needed. Other FUSE filesystems (e.g. rclone) work the same
way. The one exception is a mount directly below `/`, such as `/remote`, which
needs `-o allow_other` (and `user_allow_other` in `/etc/fuse.conf`). For mounts
outside your home, the sandbox sees the parent directory as read-only and
otherwise empty.

### Checking the isolation

`claude-sandbox test` starts a sandbox container and verifies from inside it that:

| Check                                       | Expected  |
| ------------------------------------------- | --------- |
| `api.anthropic.com` through the proxy       | reachable |
| `example.com` through the proxy             | blocked   |
| `example.com` directly, bypassing the proxy | blocked   |
| Plain HTTP through the proxy                | blocked   |
| DNS lookup of `example.com`                 | blocked   |

With the [firewall](#turning-off-the-firewall) off, it checks that the sandbox
does have direct network access and DNS instead.

## Configuration

All configuration lives in `~/.config/claude-sandbox` (or
`$XDG_CONFIG_HOME/claude-sandbox`). Changes take effect on the next run.

`claude-sandbox` creates the files that are missing there from the defaults in
[`config/`](config/), and never changes existing ones. To go back to a default,
or to get the new one after updating `claude-sandbox`, delete your copy.

| File                                                  | Purpose                                         |
| ----------------------------------------------------- | ----------------------------------------------- |
| [`settings.conf`](config/settings.conf)               | Defaults for the command-line options           |
| [`allowlist`](config/allowlist)                       | Domains the sandbox may reach over HTTPS        |
| [`Containerfile`](config/Containerfile)               | The sandbox image (Arch Linux + Claude Code)    |
| [`packages.txt`](config/packages.txt)                 | Arch packages installed in the sandbox image    |
| [`proxy.Containerfile`](config/proxy.Containerfile)   | The proxy image (Alpine + tinyproxy)            |
| [`tinyproxy.conf.tmpl`](config/tinyproxy.conf.tmpl)   | tinyproxy configuration (Go template)           |

### Settings

`settings.conf` holds one `key = value` per line; `#` starts a comment:

```
gpu = true
```

| Setting    | Default | For one run                     | Description                                 |
| ---------- | ------- | ------------------------------- | ------------------------------------------- |
| `gpu`      | `false` | `--gpu`, `--no-gpu`             | Pass the host's GPU through                 |
| `display`  | `false` | `--display`, `--no-display`     | Let apps open windows on your desktop       |
| `firewall` | `true`  | `--firewall`, `--no-firewall`   | Only allow HTTPS to the allowlisted domains |

The options go before the command and override the file. A file with a mistake
in it is an error: `claude-sandbox` won't run until you fix it.

#### Turning off the firewall

With `firewall = false` or `--no-firewall`, the sandbox is on Podman's default
network, without the proxy: it can reach any host on the internet and your
local network, on any port. Anything the sandbox can read, including your
project and the Claude Code login in the sandbox home, can then be sent
anywhere. `claude-sandbox` prints a reminder on each run with the firewall off.

### Allowing more domains

The allowlist holds one extended regular expression per line, matched against
the `host:port` of each HTTPS connection. Always anchor patterns so that, for
example, `api.anthropic.com.evil.com` can't slip through:

```
^registry\.npmjs\.org:443$
```

The allowlist ships with the hosts Claude Code needs, some optional Anthropic
hosts, OpenCode's own hosts, the Google Antigravity hosts, and commented-out
entries for common package registries (npm, PyPI). `crates.io` is enabled. Use
`claude-sandbox logs` to see which domains are being refused.

#### Google Antigravity

The Antigravity section lets tools in the sandbox (e.g. opencode with an
Antigravity auth plugin) use Gemini models through your Google account. It
allows:

- the Cloud Code hosts that serve the models: `cloudcode-pa.googleapis.com`
  and the `daily-cloudcode-pa` hosts that Antigravity uses by default
- `oauth2.googleapis.com`, to get and refresh tokens
- `www.googleapis.com`, to look up the account's email
- `antigravity.google` and the CLI's updater host, plus
  `storage.googleapis.com` for its binary, if you install the Antigravity CLI

You sign in through the browser on your host; the sandbox never needs
`accounts.google.com`. The sign-in sends the browser back to a `localhost`
port in the sandbox, which the host can't reach, so use the tool's option to
paste the redirect URL by hand (opencode's plugin offers one). Be aware that
`storage.googleapis.com` fronts every Cloud Storage bucket, not just
Antigravity's, and `www.googleapis.com` also serves other Google APIs, so a
compromised agent could read or write data it has credentials for. Comment the
section out if you don't use it.

### Adding tools to the sandbox

The sandbox image is based on Arch Linux with git, ripgrep, neovim, Python and
`base-devel`. Add the packages your projects need to
`packages.txt`, one per line; `#` starts a
comment:

```
# Go
go
```

Anything that isn't a pacman package goes in `Containerfile`.

## Development

```sh
go test ./...
```

## Resetting

To remove all containers (including running sessions), the network and the
images `claude-sandbox` created:

```sh
claude-sandbox clean
```

The next run recreates them. The sandbox home, including your Claude Code
login, and your configuration are kept; to remove them as well:

```sh
rm -rf ~/.local/share/claude-sandbox ~/.config/claude-sandbox
```

## License

[MIT](LICENSE)
