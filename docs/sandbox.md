# Sandbox

The sandbox has one job: **tau changes nothing of yours that you did not
approve.** It writes to its own scratch directory and to caches, never to the
directory you start it in or the rest of `$HOME`; an edit you approve is made
by the launcher, outside the profile (see [Approved edits](#approved-edits)). It is a fence around writes, not a way to contain a hostile
program. Reading, the network, processes and the environment are the host's, so
tau and the commands it runs see the same files, caches, credentials and
settings you do; under `--no-cwd`, the launch directory's contents are hidden
too.

tau confines itself with a macOS Seatbelt profile. The process you start resolves
its own executable, renders a profile for this launch and runs
`/usr/bin/sandbox-exec -p PROFILE tau …` as its child, for both the prompt and a
one-shot answer, so the pane stays named after tau. A missing `sandbox-exec` (anywhere but
macOS) is an error, never a reason to run unconfined. `--no-sandbox` is the one
deliberate way out; it applies to that invocation only, and the session records
it and says so once — in the scrollback at the prompt, on stderr for a one-shot
answer.

A tau that is already inside a boundary it did not launch has none of its own,
and says that instead of passing the boundary for its own. Two things count: a
container, which leaves `/run/.containerenv` or `/.dockerenv`, and a Seatbelt
profile, which refuses to be applied twice (tau probes for that refusal). The
launcher sets `TAU_SANDBOXED=1` for the tau it confines, so that tau knows the
profile is its own; a variable left exported with no profile behind it is not
believed.

There is no companion binary, image or container engine. The sandboxed tau is the
same executable, and the tools it runs — `git`, `rg`, `fd`, `jq`, `go`,
`tectonic`, `vp` — are the host's own.

## What can be written

Everything is read-only except:

| Path | Why |
| --- | --- |
| tau's state directory | transcripts, and the per-session scratch directories `bash` runs in |
| `/tmp`, `/var/tmp`, `/var/folders` | scratch space, `$TMPDIR` and the system frameworks' caches; `/tmp` is always writable |
| `~/Library/Caches`, `~/.cache` | the usual cache homes, Go's build cache among them |
| `$GOMODCACHE`, else `$GOPATH/pkg/mod`, else `~/go/pkg/mod`; `$GOCACHE` | Go's module and build caches |
| `~/.npm`, `~/.local/share/pnpm`, `~/Library/pnpm`, `~/.cargo/registry`, `~/.cargo/git` | package manager caches |
| `$VP_HOME`, `~/.local/share/vite-plus`, `~/.local/state/vite-plus` | Vite+ installs the Node.js versions and package managers it resolves here |
| `TAU_SANDBOX_WRITE` paths | anything else you name |
| `/dev/null`, `/dev/tty` and a few device nodes | shells and terminals |

The launch directory is not on the list, so tau can be started anywhere, `$HOME`
included. Git still reads it (`status`, `log`, `diff`), and
`GIT_OPTIONAL_LOCKS=0` stops Git from attempting the index refresh it cannot
write. A launch directory that is itself inside a writable path, such as one
under `/tmp`, is writable through that path.

The caches are the host's own, not copies: a module downloaded or a package built
in one place is found by the other. Only caches are writable. The programs next
to them (`~/go/bin`, `~/.cargo/bin`) are not, nor is `~/.zshrc`, `~/.ssh`,
`~/.gitconfig` or the rest of `$HOME`. The parents of a cache that a fresh machine
does not have yet (`~/go` above `~/go/pkg/mod`) can be created but not moved or
removed.

## What can be read

Everything, unless tau was started with `--no-cwd`. Then the profile denies
`file-read-data` under the launch directory: files cannot be opened and
directories cannot be listed, but names and metadata stay visible, so a tool that
stats its way up the tree still works. tau starts in its state directory instead,
moves into its scratch directory, and tells the model the directory is hidden.
The launcher passes the launch directory in `TAU_NO_CWD`, so the session still
records it and `-c` finds it again.

What tau needs to run stays readable even when the launch directory contains it,
as it does for a launch from `$HOME`: the writable paths above, the directories
on `PATH` and tau's own executable. A launch from `/` with `--no-cwd` is refused,
since it would hide everything. `--no-cwd` is enforced by the profile, so it is
refused together with `--no-sandbox` or inside a boundary tau did not launch.

## Approved edits

The profile denies tau the launch directory, so tau cannot write an edit you
approved itself. The launcher can: before starting the child it creates a Unix
socket pair, hands one end to the child as descriptor 3 (named by
`TAU_APPLY_FD`) and serves the other until the child exits. Each request is one
write, removal or rename of an absolute path; a write goes through a temporary
sibling and a rename, keeps the file's permissions and follows a symlink.

tau marks the descriptor close-on-exec and drops `TAU_APPLY_FD` from its
environment before it runs anything, so `bash`, `rg` and every other command
start with descriptors 0–2 only and cannot reach the launcher. What reaches it
is decided in tau's own code: a change the edit tools staged, inside the launch
directory or a path the user named with `@`, applied after the user said `y`
(or passed `--yes`).

Under `--no-sandbox`, or inside a boundary tau did not launch, there is no
launcher, and tau makes the approved changes itself.

## Environment

tau inherits the host's environment unchanged. The launcher adds
`TAU_SANDBOXED=1` and `GIT_OPTIONAL_LOCKS=0`, plus `TAU_NO_CWD` under `--no-cwd`, so `GOPATH`, `GOCACHE`,
`SSH_AUTH_SOCK` and the rest behave as they do outside.

The commands the model runs get that environment minus its credentials: a
variable whose name ends in `_API_KEY`, `_APIKEY`, `_TOKEN`, `_SECRET`,
`_SECRET_KEY`, `_ACCESS_KEY`, `_PRIVATE_KEY`, `_PASSWORD`, `_PASSWD` or
`_CREDENTIALS` (in any case) is left out of every `bash` call. That covers
`DEEPSEEK_API_KEY`, which is otherwise the one secret a prompt-injected command
finds without looking. `TAU_BASH_ENV` names the variables to pass through anyway,
space-separated, e.g. `TAU_BASH_ENV="GH_TOKEN NPM_TOKEN"` for a session that
needs `gh` or a private registry. This narrows one path, not all of them: a
command can still read a credential from a file.

## Settings

Launcher flags come before every other flag. `--no-cwd` hides the launch
directory, as above. `--dry-run` prints the planned command without running
anything.

| Variable | Effect |
| --- | --- |
| `TAU_SANDBOX_WRITE` | Space-separated absolute paths to make writable. |
| `TAU_SANDBOX_PROFILE` | Raw Seatbelt rules appended last, e.g. a `(deny file-write* (subpath "/path"))` to protect one more thing. |

The old `--tmp` flag is gone: tau writes the launch directory only through an
approved edit, and every session has a scratch directory of its own.

## What it does not do

- It does not stop a command reading secrets from files, using the network,
  signalling other processes or reaching the keychain. If you want that, this is
  not the tool.
- The shared caches and `/tmp` are writable by anything, so a command can fill
  them or corrupt a cache entry. Go and the package managers check what they
  read from their caches, so that costs a rebuild, not a wrong build.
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

On macOS the same run also executes `TestSeatbelt`, which applies the profile for
real. It is skipped when the suite itself already runs under a Seatbelt profile,
which cannot be nested:

```sh
go test ./internal/sandbox -run TestSeatbelt -count=1 -v
```

The probe runs a shell under the generated profile rather than tau, and puts a
throwaway home and launch directory under `/Users/Shared`, outside the writable
temporary folder. It checks that the launch directory is read but not written,
that the state directory with its scratch directories, `/tmp` and the shared
caches are writable, and that the home directory, its programs and the rest of
the host are not. Under `--no-cwd` it checks that the launch directory's files
and listing cannot be read while its metadata can, and that a launch from
`$HOME` keeps the caches usable. Update the profile
golden with `go test ./internal/sandbox -run TestPlan$ -update`.
