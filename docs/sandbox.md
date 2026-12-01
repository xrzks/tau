# Sandbox

The sandbox has one job:
**tau changes nothing of yours outside the directory you started it in.** It
writes that directory, its own state and caches, never the rest of `$HOME`;
inside the launch directory, `.git` directories and `.env*` files stay closed,
so git is always your way back from an edit (see [Edits](edits.md) for keeping
and reverting). It is a fence around writes, not a way to contain a hostile
program. Reading, the network, processes and the environment are the host's —
save the one socket below —, so tau and the commands it runs see the same files,
caches, credentials and settings you do; under `--no-cwd`, the launch
directory's contents are hidden too.

tau confines itself with a macOS Seatbelt profile. The process you start
resolves its own executable, renders a profile for this launch and runs
`/usr/bin/sandbox-exec -p PROFILE tau …` as its child, for both the prompt and a
one-shot answer, so the pane stays named after tau. A missing `sandbox-exec`
(anywhere but macOS) is an error, never a reason to run unconfined.
`--no-sandbox` is the one deliberate way out; it applies to that invocation
only, and the session records it and says so once — in the conversation at the
prompt, on stderr for a one-shot answer.

A tau that is already inside a boundary it did not launch has none of its own,
and says that instead of passing the boundary for its own. Two things count: a
container, which leaves `/run/.containerenv` or `/.dockerenv`, and a Seatbelt
profile, which refuses to be applied twice (tau probes for that refusal). The
launcher sets `TAU_SANDBOXED=1` for the tau it confines, so that tau knows the
profile is its own; a variable left exported with no profile behind it is not
believed.

There is no companion binary, image or container engine. The sandboxed tau is
the same executable, and the tools it runs — `git`, `rg`, `fd`, `jq`, `go`,
`tectonic`, `vp` — are the host's own.

## What can be written

Everything is read-only except:

| Path                                                                                   | Why                                                                                   |
| -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| the launch directory, except `.git` and `.env*` at any depth                           | the edits; left out under `-ro` and `--no-cwd`, and when it is `$HOME` or above it    |
| tau's state directory                                                                  | transcripts, the per-session scratch directories and the snapshots of each turn       |
| `/tmp`, `/var/tmp`, `/var/folders`                                                     | scratch space, `$TMPDIR` and the system frameworks' caches; `/tmp` is always writable |
| `~/Library/Caches`, `~/.cache`                                                         | the usual cache homes, Go's build cache among them                                    |
| `$GOMODCACHE`, else `$GOPATH/pkg/mod`, else `~/go/pkg/mod`; `$GOCACHE`                 | Go's module and build caches                                                          |
| `~/.npm`, `~/.local/share/pnpm`, `~/Library/pnpm`, `~/.cargo/registry`, `~/.cargo/git` | package manager caches                                                                |
| `$VP_HOME`, `~/.local/share/vite-plus`, `~/.local/state/vite-plus`                     | Vite+ installs the Node.js versions and package managers it resolves here             |
| `TAU_SANDBOX_WRITE` paths                                                              | anything else you name                                                                |
| `/dev/null`, `/dev/tty` and a few device nodes                                         | shells and terminals                                                                  |

tau can be started anywhere, `$HOME` included, but a launch directory that is
`$HOME` or a directory above it stays read-only: making it writable would open
all of `$HOME`. That holds however the directory is spelled: on a
case-insensitive volume `/users/you` is `$HOME` too, and so is its path under
`/System/Volumes/Data`. `-ro` reaches the launcher too: it reads tau's flags
exactly as tau will, before it applies the profile, so a read-only session's
launch directory is closed by the profile and not only by withholding tools. Git
still reads `.git` (`status`, `log`, `diff`), and `GIT_OPTIONAL_LOCKS=0` stops
it from attempting the index refresh it cannot write; `commit`, `checkout` and
the rest fail. A launch directory that is itself inside a writable path, such as
one under `/tmp`, is writable through that path, `.git` and `.env*` included.

The caches are the host's own, not copies: a module downloaded or a package
built in one place is found by the other. Only caches are writable. The programs
next to them (`~/go/bin`, `~/.cargo/bin`) are not, nor is `~/.zshrc`, `~/.ssh`,
`~/.gitconfig` or the rest of `$HOME`. The parents of a cache that a fresh
machine does not have yet (`~/go` above `~/go/pkg/mod`) can be created as
directories, not as links, and cannot be moved or removed. Nor can the writable
paths themselves be moved, removed or replaced by a link, though everything in
them can: each launch resolves them again, and a link left in one's place would
send the next session's writes wherever it points. `go clean -modcache` and the
like therefore empty a cache but leave its directory. A cache that resolves to
`$HOME` or above it stays read-only.

## What can be read

Everything, unless tau was started with `--no-cwd`. Then the profile denies
`file-read-data` under the launch directory: files cannot be opened and
directories cannot be listed, but names and metadata stay visible, so a tool
that stats its way up the tree still works. tau starts in its state directory
instead, moves into its scratch directory, and tells the model the directory is
hidden. The launcher passes the launch directory in `TAU_NO_CWD`, so the session
still records it and `-c` finds it again.

What tau needs to run stays readable even when the launch directory contains it,
as it does for a launch from `$HOME`: the writable paths above, the directories
on `PATH` and tau's own executable. A launch from `/` with `--no-cwd` is
refused, since it would hide everything. `--no-cwd` is enforced by the profile,
so it is refused together with `--no-sandbox` or inside a boundary tau did not
launch.

## Processes that outlive the sandbox

The fence covers what tau starts, not what was already running. A tmux server
that outlived the shell it was started from is outside every profile tau
applies, and the panes, windows and `run-shell` commands it starts are its
children: asking it for one is a write made by a process the sandbox never
covered. The profile therefore refuses `network-outbound` to tmux's socket
directories — `$TMUX_TMPDIR`, else `$TMPDIR` and `/tmp`, each with `tmux-<uid>`
beneath — so `tmux new-window` and the like fail with `Operation not permitted`
instead of escaping. A server started from inside the profile inherits it and
helps nothing. `TAU_SANDBOX_PROFILE` is appended last, so a session that drives
tmux on purpose can grant one socket back:

```sh
export TAU_SANDBOX_PROFILE='(allow network-outbound (remote unix-socket (subpath "/private/tmp/tmux-501")))'
```

## Snapshots

Before and after every turn tau records the launch directory in a git
repository under its state directory (`snapshots/<session-id>`), with the launch
directory as its work tree. It honours the project's `.gitignore` and
`.git/info/exclude`, never writes the project's own `.git`, and runs with hooks,
signing and automatic gc off. The project's `.gitattributes` do not apply to
it, so no line-ending conversion, filter or keyword expansion changes the bytes
a revert writes back. A launch directory that holds the state directory, such as
`~/.local`, leaves the state out of its snapshots. A revert is a
`git checkout` from that repository, made by tau inside the profile like any
other write. The repository is deleted when the session ends, and a leftover
one untouched for a day is removed at the next start.

## Environment

tau inherits the host's environment unchanged. The launcher adds
`TAU_SANDBOXED=1` and `GIT_OPTIONAL_LOCKS=0`, plus `TAU_NO_CWD` under
`--no-cwd`, so `GOPATH`, `GOCACHE`, `SSH_AUTH_SOCK` and the rest behave as they
do outside.

The commands the model runs get that environment minus its credentials: a
variable whose name ends in `_API_KEY`, `_APIKEY`, `_TOKEN`, `_SECRET`,
`_SECRET_KEY`, `_ACCESS_KEY`, `_PRIVATE_KEY`, `_PASSWORD`, `_PASSWD` or
`_CREDENTIALS` (in any case) is left out of every `bash` call. That covers
`DEEPSEEK_API_KEY`, which is otherwise the one secret a prompt-injected command
finds without looking. `TAU_BASH_ENV` names the variables to pass through
anyway, space-separated, e.g. `TAU_BASH_ENV="GH_TOKEN NPM_TOKEN"` for a session
that needs `gh` or a private registry. This narrows one path, not all of them: a
command can still read a credential from a file.

## Settings

Launcher flags come before every other flag. `--no-cwd` hides the launch
directory, as above. `--dry-run` prints the planned command without running
anything.

| Variable              | Effect                                                                                                     |
| --------------------- | ---------------------------------------------------------------------------------------------------------- |
| `TAU_SANDBOX_WRITE`   | Space-separated absolute paths to make writable.                                                           |
| `TAU_SANDBOX_PROFILE` | Raw Seatbelt rules appended last, e.g. a `(deny file-write* (subpath "/path"))` to protect one more thing. |

## What it does not do

- It does not stop a command reading secrets from files, using the network,
  signalling other processes or reaching the keychain. If you want that, this is
  not the tool.
- The tmux sockets are refused, but the class they belong to is not closed: a
  process that was already running outside the profile will still do what it is
  asked — `launchctl`, an Apple Event to a terminal program, an editor's
  language server, `ssh` to this machine. Denying those would mean denying the
  network, signals and XPC altogether, which is a container's job, not a write
  fence's.
- The shared caches and `/tmp` are writable by anything, so a command can fill
  them or change what is in them. Not every tool checks what it reads back: npm
  verifies its cache, but Go trusts the extracted modules in `$GOMODCACHE` and
  the build results in `$GOCACHE` (`go mod verify` and `go clean -cache` are the
  checks), and Cargo trusts the sources it unpacked under
  `~/.cargo/registry/src`. A command that edits one changes what the host's
  next build of a project using it compiles, outside the sandbox.
- `.git` and `.env*` are protected by their path. A directory that holds one,
  below the launch directory, can still be moved out to `/tmp`, where its `.git`
  or `.env` is writable, and moved back, or removed there. Only the launch
  directory's own `.git` and `.env*` cannot be reached this way.
- `sandbox-exec` is deprecated by Apple, though macOS's own tools still use it;
  a future release could remove it.
- Programs that are setuid (`ps`, `top`) cannot run under it.

## Sandbox tests

The default suite checks the planned profile, with and without `--no-cwd`,
against a golden file built from an isolated fixture:

```sh
go test ./...
go test ./internal/sandbox -run TestPlan -v
```

On macOS the same run also executes `TestSeatbelt`, which applies the profile
for real. It is skipped when the suite itself already runs under a Seatbelt
profile, which cannot be nested:

```sh
go test ./internal/sandbox -run TestSeatbelt -count=1 -v
```

The probe runs a shell under the generated profile rather than tau, and puts a
throwaway home and launch directory under `/Users/Shared`, outside the writable
temporary folder. It checks that the launch directory is written but its `.git`
directories and `.env*` files at any depth are not, that a read-only session
writes none of it, that the state directory with its scratch directories,
`/tmp` and the shared caches are writable, that a cache cannot be moved or
replaced by a link, and that the home directory, its programs and the rest of
the host are not. Under `--no-cwd` it checks that the launch directory's files
and listing cannot be read while its metadata can, and that a launch from
`$HOME` keeps the caches usable. Update the profile
golden with `go test ./internal/sandbox -run TestPlan$ -update`.
