# tau

`tau` is a terminal assistant for quick questions and small edits, built for
DeepSeek. Start it, ask something, and it works for a moment — thinks, runs a
command, reads a file, looks something up — then answers. The question and the
answer stay in your terminal's scrollback like the output of any other command.

tau can **read** the directory you start it in (unless you pass `--no-cwd`). Its
tools write only to a scratch directory of its own; the files it changes in your
tree are the small **edits** you approve — replace `x` with `y` everywhere, fix
a typo, add a parameter and update its callers. Each change is staged rather than
written, and the launcher applies your files' diffs only once you approve them.
Bigger coding tasks are for a coding agent.

Its tools are `bash` (run in the scratch directory), `read`, `grep` and `glob`
(through ripgrep, when it is installed), `write`, `edit`, `replace`, `delete`
and `move` (see [Edits](#edits)), `search` and `fetch` against the DeepSeek web
APIs, and `ask`, which puts a clarifying question to you as a small form.
Read-only calls in one step run at the same time. The chat transport uses the
OpenAI `chat/completions` wire format; this is not a multi-provider client.

## Install

```sh
go install github.com/xrzks/tau@latest
```

Requires Go 1.27 or newer and macOS, whose Seatbelt sandbox tau uses to confine
itself. tau is one self-contained binary, and the sandboxed copy it launches is
itself, so a build copied anywhere on `PATH` works too (see
[Development](#development)).

Set `DEEPSEEK_API_KEY` to your DeepSeek API key.

## Usage

```text
tau [sandbox options] [options] [question...]
```

With a terminal on both stdin and stdout, tau opens its prompt inline, under
your shell line: no full-screen takeover. A question given as arguments is sent
first. Each tool call is printed into the scrollback as it starts
(`● bash uname -a`, `● fetch go.dev/doc`), so you see the steps behind an
answer, and a status line under them says what is running, then gives way to
the answer as it streams. The finished answer is printed into the scrollback as
rendered Markdown, and the prompt comes back for a follow-up in the same
conversation.

The prompt stays open while tau works. `enter` steers the run: the model reads
your message as soon as the tool calls it is making are answered, or right
after the answer it is giving, and goes on from there. `tab` queues a follow-up
instead, sent as a question of its own once the run ends. Both wait under the
status line (`↳ steering: …`, `↳ queued: …`) until they are sent, and an
interrupt or a failed run puts whatever was not sent back in the prompt. A
`/name` typed during a run is always queued.

With piped input or output, tau answers once and exits. Piped stdin is attached
to the question in a `<stdin>` block, or is the question when there are no
words. The answer goes to stdout as plain Markdown; a status line goes to stderr
only when stderr is a terminal. Edits are not applied: they follow the answer as
a patch that `git apply` takes, unless `--yes` applies them.

## Options

| Flag                         | Alias | Description                                                                        |
| ---------------------------- | ----- | ---------------------------------------------------------------------------------- |
| `--continue`                 | `-c`  | continue the newest session in this directory                                      |
| `--reasoning-effort <level>` | `-e`  | thinking level: `low`, `high` or `max` (default: `low`, or `TAU_REASONING_EFFORT`) |
| `--read-only`                | `-ro` | answer only: withhold the editing tools (implied by `--no-cwd`)                    |
| `--review <when>`            |       | when to review staged edits: `end` (after the turn, default) or `each`             |
| `--yes`                      | `-y`  | apply staged edits without review                                                  |
| `--model <name>`             |       | DeepSeek model (default: `deepseek-flash`, or `TAU_MODEL`)                         |
| `--base-url <url>`           |       | DeepSeek API base URL (default: `https://api.deepseek.com`, or `TAU_BASE_URL`)     |
| `--help`                     | `-h`  | show help                                                                          |
| `--version`                  | `-v`  | print the version                                                                  |

Sandbox options come before any other option:

| Flag           | Description                                                  |
| -------------- | ------------------------------------------------------------ |
| `--no-cwd`     | hide the launch directory's contents from tau; implies `-ro` |
| `--no-sandbox` | run unconfined, and say so                                   |
| `--dry-run`    | print the planned `sandbox-exec` command without running it  |

See [Sandbox](#sandbox) and [configuration](docs/configuration.md) for the
environment variables.

## Examples

```sh
# open a prompt; ask, read the answer, ask a follow-up
tau

# send the question first, then stay open for follow-ups
tau how do I list open ports

# attach stdin; the answer goes to stdout
cat err.log | tau why does this fail

# stage the edits, then review each file with /apply
tau rename getUser to fetchUser

# continue the newest session from this directory
tau -c

# answer only: no edits
tau -ro

# hide the current directory's contents from tau
tau --no-cwd

# think harder
tau -e high
```

## Exit status

| Code  | Meaning                    |
| ----- | -------------------------- |
| `0`   | success                    |
| `1`   | the run failed             |
| `2`   | usage or environment error |
| `130` | interrupted                |

## Keys and commands

| Key / command                        | Effect                                                                                             |
| ------------------------------------ | -------------------------------------------------------------------------------------------------- |
| `enter`                              | send the question; during a run, steer it                                                          |
| `tab`                                | during a run, queue a follow-up for when it ends                                                   |
| `shift+enter`, `alt+enter`, `ctrl+j` | insert a newline                                                                                   |
| `esc`                                | interrupt the run, else clear the prompt                                                           |
| `ctrl+c`                             | clear the prompt, else interrupt the run, else quit                                                |
| `ctrl+d`                             | quit, on an empty prompt                                                                           |
| `ctrl+t`                             | cycle the thinking level for the next question, and say so                                         |
| `/new [question]`                    | start a fresh conversation, optionally with a question                                             |
| `/apply`                             | review the staged edits and apply them (see [Edits](#edits))                                       |
| `/exit`, `/quit`                     | quit                                                                                               |
| `/name [args]`                       | run one of your commands or skills; `/` opens a menu (see [Commands and skills](docs/commands.md)) |
| `@path`                              | name a file; a menu completes it (`tab` takes the choice)                                          |

While the `ask` form is open it owns the keyboard; `esc` dismisses it unanswered
and `ctrl+c` interrupts the run. Your answers are echoed into the scrollback.

`@` completes the launch directory's files fuzzily (`@revgo` finds
`internal/tui/review.go`); `@~/`, `@/` and `@../` walk directories instead, one
level at a time. `up`/`down` move through the menu, `tab` or `enter` takes the
highlighted path, `esc` closes it.

## Edits

The edit tools never write a file. `edit` replaces one exact snippet, `replace`
rewrites a string or regular expression across files (respecting `.gitignore`),
`write` sets a whole file, and `delete` and `move` remove and rename. Each change
is staged, and `read` shows the staged version to the model. A command can
produce an edit too: the model runs a formatter or `jq` on a copy in scratch and
stages the result with `write`'s `from`.

Nothing opens when the turn ends: while changes are staged, a line under the
prompt counts them (`● 2 staged changes · /apply to review`). `/apply` opens a
panel in the prompt's place that lists the staged files with the selected one's
diff under it. Only what you decide goes into the scrollback; the diffs do not.

| Key              | Effect                                            |
| ---------------- | ------------------------------------------------- |
| `↑`/`↓`, `k`/`j` | select a file                                     |
| `pgdn`/`pgup`    | scroll its diff (also `space`, `ctrl+d`/`ctrl+u`) |
| `y`              | apply this file                                   |
| `n`              | drop this file's change                           |
| `r`              | send it back to the model with an optional note   |
| `a`              | apply every file left                             |
| `esc`, `q`       | close; the rest stay staged for the next `/apply` |
| `ctrl+c`         | close and interrupt the run                       |

`--review each` opens the same panel on each change as the model makes it, and
the model reads your answer before going on. `--yes` applies everything without
asking. The model hears what you decided with your next question, or, when you
sent a file back, as soon as the panel closes, and revises it then.

Edits may touch the launch directory and any path you name with `@` in the
conversation (a directory allows everything under it); a symlink cannot carry
an edit anywhere else. A file that changed on disk after it was staged still
takes the change when the two do not overlap, as with a three-way merge, and is
refused when they do. There is no undo: use git. `-ro`/`--read-only` turns
editing off, and so does `--no-cwd`.

## Scratch

Each session has its own scratch directory,
`~/.local/state/tau/scratch/<session-id>/`. `bash` runs there and `write`
writes there directly, so the model can try code, download and convert files, or draw a
plot, and point you at the absolute path of anything worth keeping. Scratch
directories outlive their session; one untouched for 30 days, or left empty for
an hour, is removed the next time tau starts.

## Sandbox

tau runs itself under a macOS Seatbelt profile (`sandbox-exec`): the process you
start applies the profile to a second copy of itself and runs that as its child.
If `sandbox-exec` is missing, as on Linux, tau stops rather than run unconfined.
`--no-sandbox` is the one deliberate way out, and tau says so when it is used.

Writes are fenced: only tau's state directory (transcripts and scratch),
`/tmp` and the other temporary folders, and the caches the host's tools use
(`~/Library/Caches`, `~/.cache`, Go's module cache, `~/.npm` and so on) are
writable. The directory you start tau in is read-only, as is the rest of
`$HOME`. The edits you approve are made by the launcher, which stays outside
the profile and takes them from tau over a socket that no command tau runs
inherits.

Reads are open, except under `--no-cwd`: then the contents of the launch
directory — files and listings — cannot be read, tau starts in its state
directory, and the model is told the directory is hidden. Names and metadata
stay visible, and what tau needs to run stays readable even when the launch
directory contains it (starting from `$HOME`, say). `--no-cwd` needs tau's own
sandbox, so it is refused together with `--no-sandbox`.

This is a guard against accidents, not a boundary against a hostile command: a
`bash` call can still read `~/.ssh` or anything else you can, and use the
network. What it does not get is the credentials in tau's environment:
`DEEPSEEK_API_KEY` and every other `*_API_KEY`, `*_TOKEN`, `*_SECRET` or
`*_PASSWORD` variable is left out of a command's environment, unless
`TAU_BASH_ENV` names it.

`--dry-run` prints the planned `sandbox-exec` command without running it.
`TAU_SANDBOX_WRITE` makes more paths writable and `TAU_SANDBOX_PROFILE` adds raw
profile rules. The full list of paths and the probe tests are in
[docs/sandbox.md](docs/sandbox.md).

## More

| Topic                                | Document                                       |
| ------------------------------------ | ---------------------------------------------- |
| Configuration and behaviour limits   | [docs/configuration.md](docs/configuration.md) |
| Commands and skills from `~/.agents` | [docs/commands.md](docs/commands.md)           |
| Sandbox: paths, environment, tests   | [docs/sandbox.md](docs/sandbox.md)             |
| Sessions and transcript records      | [docs/sessions.md](docs/sessions.md)           |
| Images: limits and re-encoding       | [docs/images.md](docs/images.md)               |

## Development

```sh
go test ./...
go vet ./...
go build .
```

The [justfile](justfile) wraps the rest: `just build` writes `bin/tau`,
`just check` runs golangci-lint, `gofmt`, `go vet` and the race-enabled tests as
CI does, and `just fuzz` fuzzes the parsers of untrusted input. The sandbox
tests apply the Seatbelt profile for real, so the suite runs on macOS.

`tau --version` reports the version Go records at install time. To stamp a
version into a local build, use `go build -ldflags "-X main.version=v1.0.0" .`.

The root `main.go` is a thin entry point that hands the arguments to
`internal/sandbox`, which applies the Seatbelt profile and runs a second copy of
tau as its child. `internal/cli` defines the command and flags using
`urfave/cli/v3` and wires the agent to the inline prompt in `internal/tui` or to
a one-shot answer on stdout. `internal/agent` owns the run loop and session
transcripts, `internal/openai` the DeepSeek transport, and `internal/tool` the
tools. `internal/change` stages edits until you decide on them, and
`internal/apply` makes the approved ones from the launcher. `internal/catalog`
loads your commands and skills.

## License

MIT. See [LICENSE](LICENSE).
