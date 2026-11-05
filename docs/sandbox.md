# Container boundary

tau runs its prebuilt Linux companion in rootless Podman. The process you start
resolves the container command and runs Podman as its child, for both TUI and
headless mode, so the pane stays named after tau rather than after the Podman
client Podman re-executes. A missing companion, missing image or unavailable Podman is an
error, never a reason to run unconfined. `--no-sandbox` is the one deliberate way out; it
applies to that invocation only, and the session records it and says so once —
in the transcript under the TUI, on stderr in headless mode. A tau started
inside a container it did not launch — one carrying Podman's or Docker's
marker — has no boundary of tau's own either, and says that instead of passing
the container's for its own — unless `--no-sandbox` says so explicitly, which
then names the reason the flag does.

The launch directory and tau's state directory are writable; `~/.gitconfig` and
`~/.agents/skills` are mounted read-only, and tau itself is the host-built
binary bind-mounted at `/usr/local/bin/tau`. The rest of `$HOME` is an ephemeral
tmpfs, and the rest of the host filesystem, host binaries, the SSH agent and the
container-engine socket are not visible. The root filesystem is read-only, all
capabilities are dropped, `no-new-privileges` is set, SELinux labels are
disabled (`label=disable`) so the host mounts need no relabeling, the process
runs as the host UID and GID, `/tmp` is a tmpfs, and the Go caches sit on named
volumes that survive `--rm`. Container paths equal host paths, so mounts reuse
the paths the agent sees on the host. No ports are published: the container has
outbound network only. A launch directory that contains `$HOME` is refused.

On macOS the Raycast clipboard directory,
`$HOME/Library/Application Support/com.raycast.macos/clipboard`, is also mounted
read-only at the same absolute path, so a path copied from Raycast works as-is.
Absence is silent; a directory that is inaccessible, not a directory, or reached
through a symlink below `$HOME` is skipped with a warning on stderr (and in
`--dry-run`, which prints the mounts without contacting the engine). The whole
directory becomes readable by every tool, including unrelated clipboard history:
read-only prevents modification, not disclosure. A workdir or state directory at
or inside that clipboard directory is refused at planning time rather than
granting it write access. No other Raycast or `Library` path is mounted, and
this applies to `--tmp` launches too. The mount uses the canonical `$HOME`, so a
path spelled through a home-directory alias may not resolve; symlinks *inside*
the clipboard authorize no extra mount, and a target outside it fails with the
normal read error.

The boundary protects the host, not the credential: `DEEPSEEK_API_KEY` is in the
container's environment, so a prompt-injected `bash` command can print it.
Keeping the key on the host and proxying the API would close that; it is not
built.

The environment is a short allowlist, not a copy of the host's: `COLORTERM`,
`NO_COLOR`, `LANG`, `LC_ALL`, `TZ`, the model settings (`TAU_MODEL`,
`TAU_BASE_URL`, `TAU_REASONING_EFFORT`, `TAU_SYSTEM_PROMPT_FILE`),
`DEEPSEEK_API_KEY`, `GH_TOKEN`, `GITHUB_TOKEN`, plus whatever `TAU_SANDBOX_ENV`
names. `XDG_STATE_HOME` is set, not forwarded, to the resolved parent of the
mounted state directory, so transcripts land in the mount even when the
host path contains a symlink. `TAU_SYSTEM_PROMPT_FILE` is forwarded unchanged, so the file is readable
only if it lies under a mounted path. `TERM` is rewritten to `xterm-256color`
(or kept as `dumb`) because the pty belongs to Podman and the image carries
Debian's minimal terminfo, which has no entry for kitty, ghostty, wezterm,
alacritty or `tmux-256color`; advertising a base the image knows lets
`COLORTERM` carry the truecolor bit instead of tau guessing at a screen it
cannot query.

`--tmp [DIR]` runs tau from a scratch directory (default
`${TMPDIR:-/tmp}/tau-scratch`) and does not mount the host launch directory at
all, which suits clean experiments. `--dry-run` prints the planned Podman
command without building anything or contacting the engine. `TAU_SANDBOX_ARGS`
supplies raw Podman options, so it can weaken the boundary deliberately, e.g.
`TAU_SANDBOX_ARGS="--network=none"`.

`just sandbox-image` builds `localhost/tau:latest`, taking the Go version from
`go.mod`. Rebuild it when the Containerfile or Go version changes; tau source
changes need only `just build`. Every normal launch checks that the image exists,
and Podman is told never to pull, so a missing image is an error rather than a
download. Running an installed pair needs neither Go nor a source checkout on the
host.

There is no runtime source discovery, binary cache, automatic build, or image-baked
agent. The old `--build` flag and `TAUBUBBLE_*`, `TAU_SANDBOX_SRC`, and
`TAU_SANDBOX_GOARCH` settings are no longer supported.

Git metadata is resolved on the host before mounts are constructed and is
mounted **read-only**: the repository's `.git`, and for a linked worktree or a
nested launch the common directory or ancestor metadata that discovery needs.
Ordinary checkouts, linked worktrees, and launches from nested directories all
keep their index, objects, refs, hooks, and config readable, so `status`, `log`,
`diff`, `ls-files`, and the file picker work. A nested launch exposes the
ancestor's Git metadata and its `AGENTS.md` files, **not** its other working
files. Guidance loads from the project root down, so those files are mounted
individually and read-only; a symlinked one is left out with a warning, because
it could point anywhere on the host.

The mount is the protection rather than a list of protected paths: hooks,
`core.pager` and `core.fsmonitor` in config, `core.hooksPath`, and config
`include.path` and `includeIf` targets cannot be modified, renamed, or created
from inside, because bind mounts cannot be written. The launcher resolves the
effective `core.hooksPath` and every include target on the host, following the
include chain and its conditions; one that lands in the writable launch or state
directory is mounted read-only at its real path, and a missing or symlinked one
there refuses the launch rather than leaving a writable hook or include behind.
A bare repository has no working tree, so it has nothing to write and the launch
directory itself is mounted read-only. **Staging and committing happen on the
host**; `git add` fails at the read-only index.
`GIT_DISCOVERY_ACROSS_FILESYSTEM=1` keeps discovery working across the bind
mounts, `GIT_OPTIONAL_LOCKS=0` stops Git from attempting the index refresh it
cannot write, and `safe.directory=*` skips the ownership check the mounts would
otherwise fail.

Existing `.env` and `.env.*` files directly in the launch directory are masked
as empty read-only files, because they are secrets tau has no business reading.
`.example`, `.sample`, and `.template` suffixes are left alone; nested and newly
created files are not masked.

## Sandbox tests

The default suite checks the exact Podman arguments using isolated Git fixtures;
it requires Git but never invokes Podman or compiles anything:

```sh
go test ./...
go test ./internal/sandbox -run TestPlan -v
```

For actual mount isolation, run this **on the host** with a working rootless
Podman installation and an already-built `localhost/tau:latest` image:

```sh
TAU_SANDBOX_TEST_PODMAN=1 go test ./internal/sandbox -run TestPodman -count=1 -v
```

The integration suite uses temporary repositories and an isolated home/state,
replaces tau's entrypoint with a shell probe, and neither pulls nor builds an
image or binary. A fixture file stands in for the companion mount. It checks ordinary and
linked checkouts at root and nested launch paths: Git metadata cannot be
modified, removed, or added to, staging is refused, the read path still works,
expected writable paths work, environment files are masked, and unrelated host
files remain invisible. Without the opt-in variable it is skipped; when
explicitly enabled, missing Podman or a missing image is a failure.
