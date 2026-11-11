# Sandbox

The sandbox has one job: **no accidental writes to important files.** It is a
fence around writes, not a way to contain a hostile program. Reading, the
network, processes and the environment are the host's, so tau and the commands it
runs see the same files, caches, credentials and settings you do; they just
cannot change most of them.

tau confines itself with a macOS Seatbelt profile. The process you start resolves
its own executable, renders a profile for this launch and runs
`/usr/bin/sandbox-exec -p PROFILE tau …` as its child, for both TUI and headless
mode, so the pane stays named after tau. A missing `sandbox-exec` (anywhere but
macOS) is an error, never a reason to run unconfined. `--no-sandbox` is the one
deliberate way out; it applies to that invocation only, and the session records
it and says so once — in the transcript under the TUI, on stderr in headless
mode.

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
| the launch directory | the project (the project root only for a launch from it; a nested launch writes its own directory, not the project above) |
| tau's state directory | transcripts |
| `/tmp`, `/var/tmp`, `/var/folders` | scratch space, `$TMPDIR` and the system frameworks' caches; `/tmp` is always writable |
| `~/Library/Caches`, `~/.cache` | the usual cache homes, Go's build cache among them |
| `$GOMODCACHE`, else `$GOPATH/pkg/mod`, else `~/go/pkg/mod`; `$GOCACHE` | Go's module and build caches |
| `~/.npm`, `~/.local/share/pnpm`, `~/Library/pnpm`, `~/.cargo/registry`, `~/.cargo/git` | package manager caches |
| `$VP_HOME`, `~/.local/share/vite-plus`, `~/.local/state/vite-plus` | Vite+ installs the Node.js versions and package managers it resolves here |
| `TAU_SANDBOX_WRITE` paths | anything else you name |
| `/dev/null`, `/dev/tty` and a few device nodes | shells and terminals |

The caches are the host's own, not copies: a module downloaded or a package built
in one place is found by the other. Only caches are writable. The programs next
to them (`~/go/bin`, `~/.cargo/bin`) are not, nor is `~/.zshrc`, `~/.ssh`,
`~/.gitconfig` or the rest of `$HOME`. The parents of a cache that a fresh machine
does not have yet (`~/go` above `~/go/pkg/mod`) can be created but not moved or
removed.

On top of the writable paths, these stay unwritable even when they sit inside one:

- **Git metadata**: the repository's `.git`, and for a linked worktree or a
  nested launch the common directory and the worktree's own directory. Hooks,
  config, refs, the index and objects can be neither changed, removed nor added
  to, whether or not the path exists yet. Reads work, so `status`, `log`, `diff`,
  `ls-files` and the file picker do. **Staging and committing happen on the
  host**; `git add` fails at the read-only index. `GIT_OPTIONAL_LOCKS=0` stops Git
  from attempting the index refresh it cannot write. A bare repository has no
  working tree, so the launch directory itself is read-only.
- **`.env` and `.env.*` files** directly in the launch directory, so a stray
  `>> .env` cannot damage them. They can still be read; `.example`, `.sample` and
  `.template` files are not covered, and neither are `.env` files that do not
  exist when tau starts.

A launch directory that contains `$HOME` is refused: it would make everything in
it writable.

## Environment

tau inherits the host's environment unchanged. The launcher adds
`TAU_SANDBOXED=1` and `GIT_OPTIONAL_LOCKS=0`, so `GOPATH`, `GOCACHE`,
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

`--tmp [DIR]` runs tau from a scratch directory (default
`${TMPDIR:-/tmp}/tau-scratch`) instead of the launch directory, which is then not
writable. This suits clean experiments. `--dry-run` prints the planned command
without running anything.

| Variable | Effect |
| --- | --- |
| `TAU_SANDBOX_WRITE` | Space-separated absolute paths to make writable. |
| `TAU_SANDBOX_PROFILE` | Raw Seatbelt rules appended last, e.g. a `(deny file-write* (subpath "/path"))` to protect one more thing. |

The old `--build` flag and the `TAUBUBBLE_*`, `TAU_SANDBOX_SRC`,
`TAU_SANDBOX_GOARCH`, `TAU_SANDBOX_ARGS`, `TAU_SANDBOX_ENV` and `TAU_SANDBOX_READ`
settings are gone: there is no container to forward variables into, and nothing
is hidden from reading.

## What it does not do

- It does not stop a command reading secrets from files, using the network,
  signalling other processes or reaching the keychain. If you want that, this is
  not the tool.
- Read-only mode (`/ro`) is unavailable. It layers `bwrap` over `bash`, and a
  process under one Seatbelt profile cannot apply a second, so `/ro` is refused
  with a message naming `bwrap`.
- The shared caches and `/tmp` are writable by anything, so a command can fill
  them or corrupt a cache entry. Go and the package managers check what they
  read from their caches, so that costs a rebuild, not a wrong build.
- `sandbox-exec` is deprecated by Apple, though macOS's own tools still use it;
  a future release could remove it.
- Programs that are setuid (`ps`, `top`) cannot run under it.

## Sandbox tests

The default suite checks the planned profile against a golden file, using
isolated Git fixtures. It needs Git and nothing else:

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

The probe uses temporary repositories, runs a shell under the generated profile
rather than tau, and puts a throwaway home directory under `/Users/Shared`. It
checks ordinary and linked checkouts at root and nested launch paths: Git
metadata cannot be modified, removed or added to, staging is refused, the read
path still works, `/tmp` and the shared caches are writable, and the home
directory, its programs and the rest of the host are not. Update the profile
golden with `go test ./internal/sandbox -run TestPlan$ -update`.
