# tau

`tau` is a terminal assistant for quick questions and small edits, built for
DeepSeek. Start it, ask something, and it works for a moment — thinks, runs a
command, reads a file, looks something up — then answers, in a full-screen view
you leave with `ctrl+c` or `/exit`.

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

tau can **read and write** the directory you start it in, except its `.git`
directories and `.env` files, so it can make small **edits** — replace `x` with
`y` everywhere, fix a typo, run a formatter, add a parameter and update its
callers. Changes land on disk as tau makes them; after each turn you **keep or
revert** each file it changed (see [Edits](#edits)). `-ro` keeps the directory
read-only, and `--no-cwd` hides it. Bigger coding tasks are for a coding agent.

Its tools are `bash` (run in the launch directory), `read`, `grep` and `glob`
(through ripgrep, when it is installed), `edit` and `write`, `search` and
`fetch` against the DeepSeek web APIs, and `ask`, which puts a clarifying
question to you as a small form. Read-only calls in one step run at the same
time. The chat transport uses the OpenAI `chat/completions` wire format; this is
not a multi-provider client.

With a terminal on both stdin and stdout, tau takes over the window: the
conversation fills the screen, the prompt sits at the bottom with the model, its
thinking level and how full its context is at its end
(`deepseek-flash · low · [####=...] 62%`), and the line above it counts the
changed files waiting for review. A question given as arguments is sent first.
Each tool call is added to the conversation as it starts (`[#] bash uname -a`,
`[#] fetch go.dev/doc`) and spins in place while it runs, so you see both the
steps behind an answer and which one is going; otherwise the last line of the
conversation says what the run is doing and how long it has taken, and the
answer streams into the conversation as rendered Markdown, LaTeX math included.
The prompt stays for a follow-up in the same conversation. The mouse wheel,
`pgup` and `pgdn` scroll the conversation; an arrow at the end of the prompt
shows you are scrolled up, where new output does not move the view, and
scrolling back to the end or sending a message follows it again. Hold `option`
(or `shift`, depending on the terminal) to select text with the mouse.

tau leaves the screen as it found it when it exits. The conversation is kept in
its session: `tau -c` brings it back, and `tau --resume` picks an earlier one.
`/new` starts another session, leaving this one for `tau --resume`.

The prompt stays open while tau works. `enter` steers the run: the model reads
your message as soon as the tool calls it is making are answered, or right
after the answer it is giving, and goes on from there. `tab` queues a follow-up
instead, sent as a question of its own once the run ends. Both wait under the
status line (`↳ steering: …`, `↳ queued: …`) until they are sent, and an
interrupt or a failed run puts whatever was not sent back in the prompt. A
`/name` typed during a run is always queued.

The share at the end of the prompt is the latest step's prompt and answer
against the model's context window; it shows once the model has answered and
turns to a warning colour at 80%. When the conversation grows long,
`/compact` has the model summarize it — the goal, the decisions, the files it
touched and what is still open — and continues from that summary, optionally
focused: `/compact the parser refactor`. Only you start it; tau never
summarizes on its own.

With piped input or output, tau answers once and exits. Piped stdin is attached
to the question in a `<stdin>` block, or is the question when there are no
words. The answer goes to stdout as plain Markdown; a status line goes to stderr
only when stderr is a terminal. There is no prompt to review edits in, so the
files the run changed are listed on stderr (`tau: changed M main.go`); use git
to undo them.

## Options

| Flag                         | Alias | Description                                                                        |
| ---------------------------- | ----- | ---------------------------------------------------------------------------------- |
| `--continue`                 | `-c`  | continue the newest session in this directory                                      |
| `--resume`                   |       | pick a session in this directory to continue                                       |
| `--reasoning-effort <level>` | `-e`  | thinking level: `low`, `high` or `max` (default: `low`, or `TAU_REASONING_EFFORT`) |
| `--read-only`                | `-ro` | answer only: the launch directory stays read-only (implied by `--no-cwd`)          |
| `--model <name>`             |       | DeepSeek model (default: `deepseek-flash`, or `TAU_MODEL`)                         |
| `--base-url <url>`           |       | DeepSeek API base URL (default: `https://api.deepseek.com`, or `TAU_BASE_URL`)     |
| `--help`                     | `-h`  | show help                                                                          |
| `--version`                  | `-v`  | print the version                                                                  |

Options come before the question: its first word ends them, so
`tau what does grep -c do` asks about `-c` rather than continuing a session.
Put `--` in front of a question that starts with a dash: `tau -- -x means?`.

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

# make the edits, then keep or revert each file with /changes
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

| Code  | Meaning                                                     |
| ----- | ----------------------------------------------------------- |
| `0`   | success                                                     |
| `1`   | the run failed, or a usage or environment error             |
| `130` | interrupted, terminated (`SIGTERM`) or the terminal hung up |

Errors are printed on stderr as one `error: …` line.

An interrupt, a termination or a hang-up cancels the run in flight and waits a
few seconds for it to stop, so the commands it started end with it.

## Keys and commands

| Key / command                        | Effect                                                                                             |
| ------------------------------------ | -------------------------------------------------------------------------------------------------- |
| `enter`                              | send the question; during a run, steer it                                                          |
| `tab`                                | during a run, queue a follow-up for when it ends                                                   |
| `shift+enter`, `alt+enter`, `ctrl+j` | insert a newline                                                                                   |
| `esc`                                | interrupt the run, else clear the prompt                                                           |
| `ctrl+c`                             | clear the prompt, else interrupt the run, else quit                                                |
| `ctrl+d`                             | quit, on an empty prompt                                                                           |
| `ctrl+t`                             | cycle the thinking level for the next question, shown at the end of the prompt                     |
| `pgup`, `pgdn`, mouse wheel          | scroll the conversation                                                                            |
| `/new [question]`                    | close this session and start a new one, optionally with a question; `/resume` has the old one       |
| `/compact [focus]`                   | replace the conversation with the model's summary of it, optionally focused                        |
| `/resume`                            | pick a session in this directory to continue                                                       |
| `/changes`                           | keep or revert the files tau changed (see [Edits](#edits))                                         |
| `/exit`, `/quit`                     | quit                                                                                               |
| `/name [args]`                       | run one of your commands or skills; `/` opens a menu (see [Commands and skills](docs/commands.md)) |
| `@path`                              | name a file or directory; a menu completes it (`tab` takes the choice)                             |

While the `ask` form is open it owns the keyboard; `esc` dismisses it unanswered
and `ctrl+c` interrupts the run. Your answers are echoed into the conversation.

`@` completes the launch directory's files, directories and symlinks fuzzily
(`@revgo` finds `internal/tui/review.go`, `@tui` finds `internal/tui/`); `@~/`,
`@/` and `@../` walk directories instead, one level at a time. `up`/`down` move
through the menu, `tab` or `enter` takes the highlighted path, `esc` closes it.

## Edits

tau changes files directly: `edit` replaces one exact snippet, `write` sets a
whole file, and `bash` does the rest — `gofmt -w`, `sed -i`, a codemod, `mv`,
`rm`, a build that regenerates files. Anything under the launch directory is
writable except `.git` directories and `.env*` files, at any depth: git stays
your way back, and tau cannot commit.

Before and after every turn tau snapshots the launch directory into a git
repository of its own (in its state directory, never your `.git`), and the files
that differ are the turn's changes. Gitignored files are not snapshotted, so a
rebuilt `dist/` or `node_modules/` is not listed, and neither are `.env*` files
or git repositories nested in the directory: tau says once which nested
repositories it leaves out, and edits inside them are yours to undo with their
own git. Nothing opens when the turn ends: the line above the prompt counts the
changes (`** 2 changed files · /changes to keep or revert`). `/changes` opens a
panel over the whole screen that lists the files with the selected one's diff
under it; the mouse wheel scrolls the diff. Only what you decide goes into the
conversation; the diffs do not.

| Key              | Effect                                              |
| ---------------- | --------------------------------------------------- |
| `↑`/`↓`, `k`/`j` | select a file                                       |
| `pgdn`/`pgup`    | scroll its diff (also `space`, `ctrl+d`/`ctrl+u`)   |
| `y`              | keep this file                                      |
| `n`              | revert it to before the turn that first changed it  |
| `r`              | send it back to the model with an optional note     |
| `a`              | keep every file left                                |
| `esc`, `q`       | close; the rest wait for the next `/changes`        |
| `ctrl+c`         | close and interrupt the run                         |

A file tau changed over several turns reverts to how it was before the first,
or, if you edited it between them, to how you left it.
A revert refuses a file you edited after tau's turn, so your own change is not
lost; a file you edit while a turn runs counts as tau's. It also refuses a file
that was gitignored before the turn, of which tau has no copy, and a file that
is now a directory with files in it. The model hears what
you decided with your next question, or, when you sent a file back, as soon as
the panel closes, and revises it then.

The snapshots belong to the session and are deleted when it ends, so `-c` starts
with nothing to review. A launch directory with more than 20 000 files, or one
that holds `$HOME`, is not snapshotted: tau says so, and with `$HOME` keeps the
directory read-only altogether. `-ro`/`--read-only` turns editing off, and so
does `--no-cwd`.

## Scratch

Each session has its own scratch directory,
`~/.local/state/tau/scratch/<session-id>/`, for files that do not belong in your
tree: the model can try code, download and convert files, or draw a plot there,
and point you at the absolute path of anything worth keeping. In a read-only
session `bash` runs there. Scratch directories outlive their session; one
untouched for 30 days, or left empty for an hour, is removed the next time tau
starts, unless its session is still running.

## Sandbox

tau runs itself under a macOS Seatbelt profile (`sandbox-exec`): the process you
start applies the profile to a second copy of itself and runs that as its child.
If `sandbox-exec` is missing, as on Linux, tau stops rather than run unconfined.
`--no-sandbox` is the one deliberate way out, and tau says so when it is used.

Writes are fenced: only the directory you start tau in, tau's state directory
(transcripts, scratch and snapshots), `/tmp` and the other temporary folders,
and the caches the host's tools use (`~/Library/Caches`, `~/.cache`, Go's module
cache, `~/.npm` and so on) are writable. Inside the launch directory, `.git`
directories and `.env*` files are not. The rest of `$HOME` is read-only, and so
is the launch directory under `-ro`, or when it is `$HOME` or a directory above
it.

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
just check    # golangci-lint (with gofmt and go vet), go test -race
just build    # bin/tau, stamped with git describe
just fuzz     # fuzz the parsers of untrusted input
```

The sandbox tests apply the Seatbelt profile for real, so the suite runs on
macOS.

`tau --version` reports the version Go records at install time. To stamp a
version into a local build, use `go build -ldflags "-X main.version=v1.0.0" .`.

The root `main.go` hands the arguments to `internal/sandbox`, which applies
the Seatbelt profile and runs a second copy of tau as its child; in that copy,
`main.go` runs the command from `internal/cli` as the other tools do, with a
context cancelled on an interrupt, a termination or a hang-up. `internal/cli`
defines the command and flags using `urfave/cli/v3` and wires the agent to the
full-screen prompt in `internal/tui` or to a one-shot answer on stdout.
`internal/agent` owns the run loop and session transcripts, `internal/openai`
the DeepSeek transport, and `internal/tool` the tools. `internal/change`
snapshots each turn and keeps or reverts the files it changed.
`internal/catalog` loads your commands and skills.

## License

MIT. See [LICENSE](LICENSE).