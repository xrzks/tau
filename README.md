# tau

A minimal terminal coding agent in Go, built for DeepSeek. It streams a model
response and runs `read`, `write`, `edit` and `bash` in your working directory,
plus `search` and `fetch` against the DeepSeek web APIs. `ask` puts a question
form to you in place of the prompt — one choice, a multiple choice, free text or
a yes/no, or several of those in a row — and the run waits for the answer. The
chat transport uses the OpenAI `chat/completions` wire format; this is not a
multi-provider client.

## Build

Requires Go, [just](https://github.com/casey/just), and rootless Podman on the
host. On macOS, start your Podman machine first.

```sh
just sandbox-image   # once; rebuild when container tools or the Go version change
just build           # builds bin/tau and bin/tau-linux from the same source
./bin/tau
```

After editing tau, run `just build` again. Startup never compiles code, builds an
image, or falls back to another copy of tau. The image contains only the toolchain
and tools; `bin/tau` mounts its Linux companion into it.

To install, copy **both** `bin/tau` and `bin/tau-linux` into the same directory on
`PATH`. The companion is located beside the actual executable, even if `tau` is
invoked through a symlink or from another project. `go install` or `go run` alone
does not provide the companion; use `--no-sandbox` for those workflows, or build
and run the pair above. The Linux architecture defaults to the host's; override
it at build time with `just arch=amd64 build` if your Podman machine needs it.

## Usage

Set `DEEPSEEK_API_KEY` to your DeepSeek API key, then run:

```
tau                      # interactive TUI
tau -p "fix the tests"   # headless, one turn
tau --continue           # resume the newest session in this directory
tau --resume <id>        # resume a session by its transcript id
```

Flags are `-p`, `-model`, `-base-url`, `-reasoning-effort`, `-context-budget`,
`--continue` and `--resume`. Launcher flags precede them and are described under
[Container boundary](#container-boundary).

A failed tool call keeps its call line, marked as failed, plus one hint row;
`ctrl+o` opens the full output of the newest call that has any, and `esc` closes
it. A successful call stays on its call line. In headless mode each call reports
its status on stderr, followed by a short preview or, for a failure, the tail of
its output.

Headless mode is selected by passing `-p` with a prompt; a blank prompt is a
usage error that points at the TUI rather than running a turn with nothing in
it. Otherwise tau starts the TUI. The answer goes to stdout and `[tool]` notices
to stderr. The TUI needs a terminal on stdin, so a script that redirects it gets
exit `2` with a pointer at `-p` instead of a program that waits forever.

Exit codes: `0` clean, `1` run failed, `2` usage or environment error, `130`
interrupted.

### Keys

| Key                                          | Effect                                                       |
| -------------------------------------------- | ------------------------------------------------------------ |
| `enter`                                      | submit the prompt                                            |
| `shift+enter`, `alt+enter`, `ctrl+j`         | insert a newline in the prompt                               |
| `tab`                                        | accept the highlighted completion                            |
| `up`, `down`                                 | move the completion highlight                                |
| `esc`                                        | close the result pane, else interrupt the run, else clear the prompt |
| `ctrl+c`                                     | interrupt the run; twice within two seconds quits            |
| `ctrl+o`                                     | show or hide the newest result in full                       |
| `ctrl+r`                                     | toggle read-only mode                                        |
| `ctrl+t`                                     | cycle the thinking level                                     |
| `pgup`, `pgdown`                             | scroll the transcript                                        |
| `ctrl+u`, `ctrl+d`                           | scroll half a page when the prompt is empty                  |
| `home`, `end`                                | jump to the top or bottom of the result pane                 |

While the `ask` form is open it owns the keyboard; `esc` dismisses it unanswered
and `ctrl+c` keeps its usual meaning.

## Container boundary

tau runs its prebuilt Linux companion in rootless Podman. The process you start
resolves the container command and runs Podman as its child, for both TUI and
headless mode, so the pane stays named after tau. A missing companion, missing
image or unavailable Podman is an error, never a reason to run unconfined.
`--no-sandbox` is the one deliberate way out; it applies to that invocation only,
and the session records it and says so once. A tau started inside a container it
did not launch also has no boundary of its own and says so.

The launch directory and tau's state directory are writable; `~/.gitconfig` and
`~/.agents/skills` are mounted read-only, and tau itself is the host-built binary
bind-mounted at `/usr/local/bin/tau`. The rest of `$HOME` is an ephemeral tmpfs,
and the rest of the host filesystem, host binaries, the SSH agent and the
container-engine socket are not visible. The root filesystem is read-only, all
capabilities are dropped, `no-new-privileges` is set, SELinux labels are disabled
(`label=disable`), the process runs as the host UID and GID, `/tmp` is a tmpfs,
and the Go caches sit on named volumes that survive `--rm`. Container paths equal
host paths. No ports are published. A launch directory that contains `$HOME` is
refused.

Git metadata is mounted read-only, so `git add` fails at the index: **staging and
committing happen on the host**. Existing `.env` and `.env.*` files directly in
the launch directory are masked as empty read-only files. On macOS the Raycast
clipboard directory is also mounted read-only at its real path, so a path copied
from Raycast works as-is.

The boundary protects the host, not the credential: `DEEPSEEK_API_KEY` is in the
container's environment, so a prompt-injected `bash` command can print it.

`--tmp [DIR]` runs tau from a scratch directory and does not mount the host launch
directory. `--dry-run` prints the planned Podman command without contacting the
engine. `TAU_SANDBOX_ARGS` supplies raw Podman options. The environment allowlist,
the full mount and Git rules, and the opt-in Podman tests are in
[docs/sandbox.md](docs/sandbox.md).

## More

Per-subsystem detail lives in `docs/`:

| Topic | Document |
| --- | --- |
| Images: limits, re-encoding, compaction and resumes | [docs/images.md](docs/images.md) |
| Container boundary: mounts, environment, Git, tests | [docs/sandbox.md](docs/sandbox.md) |
| Commands and file mentions | [docs/commands.md](docs/commands.md) |
| Compaction and the context budget | [docs/compaction.md](docs/compaction.md) |
| Project instructions and skills | [docs/instructions.md](docs/instructions.md) |
| Configuration, behaviour limits, peak pricing | [docs/configuration.md](docs/configuration.md) |
| Sessions, transcript records and resume | [docs/sessions.md](docs/sessions.md) |

## License

MIT — see [LICENSE](LICENSE).
