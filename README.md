# tau

A minimal terminal coding agent in Go, built for DeepSeek. It streams a model
response and runs `read`, `write`, `edit` and `bash` in your working directory,
`grep` and `glob` over the project (through ripgrep, when it is installed), plus
`search` and `fetch` against the DeepSeek web APIs. `task` hands a research
question to a subagent with read-only tools and returns only its report, and
read-only calls in one step run at the same time. `ask` puts a question
form to you in place of the prompt — one choice, a multiple choice, free text or
a yes/no, or several of those in a row — and the run waits for the answer. The
chat transport uses the OpenAI `chat/completions` wire format; this is not a
multi-provider client.

## Build

Requires Go, [just](https://github.com/casey/just), and macOS, whose Seatbelt
sandbox tau uses to confine itself.

```sh
just build           # builds bin/tau
./bin/tau
```

After editing tau, run `just build` again. Startup never compiles code or falls
back to another copy of tau. To install, copy `bin/tau` anywhere on `PATH`; it is
one self-contained binary, and the sandboxed copy it launches is itself. `go
install` works too. The tools the agent runs (`git`, `rg`, `fd`, `jq`, `go` and
the like) are the host's own, found on the `PATH` tau starts with; there is no
image to build.

## Usage

Set `DEEPSEEK_API_KEY` to your DeepSeek API key, then run:

```
tau                      # interactive TUI
tau -p "fix the tests"   # headless, one turn
tau --continue           # resume the newest session in this directory
tau --resume <id>        # resume a session by its transcript id
```

Flags are `-p`, `-model`, `-compact-model`, `-base-url`, `-reasoning-effort`,
`-context-budget`, `--continue` and `--resume`. Launcher flags precede them and are described under
[Sandbox](#sandbox).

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
| `enter`                                      | submit the prompt; during a run, queue it for the run        |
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

The prompt stays editable while a run is going. `enter` queues the message,
shown above the input until the model reads it, which happens once every call of
the current step has its result, before the next step. That lets you redirect
the run without throwing away the step it is on. A message queued after the
model's last step starts the next run instead. An interrupted or failed run puts
the messages it never read back in the prompt, ahead of anything typed since.
Slash commands wait until the run ends.

While the `ask` form is open it owns the keyboard; `esc` dismisses it unanswered
and `ctrl+c` keeps its usual meaning.

## Sandbox

tau runs itself under a macOS Seatbelt profile (`sandbox-exec`), and the sandbox
has one job: **no accidental writes to important files.** The process you start
applies the profile to a second copy of itself and runs that as its child, for
both TUI and headless mode, so the pane stays named after tau. If `sandbox-exec`
is missing, as on Linux, tau stops rather than run unconfined. `--no-sandbox` is
the one deliberate way out; it applies to that invocation only, and the session
records it and says so once. A tau started inside a sandbox or container it did
not launch also has no boundary of its own and says so.

Only writes are fenced. Everything is read-only except the launch directory, tau's
state directory, `/tmp` and the other temporary folders, and the caches the host's
own tools use (`~/Library/Caches`, `~/.cache`, Go's module cache, `~/.npm` and so
on), which tau shares with the host rather than keeping its own. The rest of
`$HOME`, including your dotfiles and the programs in `~/go/bin` and `~/.cargo/bin`,
cannot be changed. Reading, the network and the environment are the host's, and
the tools are too.

Git metadata is write-protected, so `git add` fails at the index: **staging and
committing happen on the host**. Existing `.env` and `.env.*` files directly in
the launch directory can be read but not changed. Read-only mode (`/ro`) is
refused under this sandbox: macOS cannot nest a second profile, and `bwrap` is
Linux-only.

This is a guard against accidents, not a boundary against a hostile command: a
`bash` call can still read `~/.ssh` or anything else you can, and use the
network. What it does not get is the credentials in tau's environment:
`DEEPSEEK_API_KEY` and every other `*_API_KEY`, `*_TOKEN`, `*_SECRET` or
`*_PASSWORD` variable is left out of a command's environment, unless
`TAU_BASH_ENV` names it.

`--tmp [DIR]` runs tau from a scratch directory instead of the launch directory.
`--dry-run` prints the planned `sandbox-exec` command without running it.
`TAU_SANDBOX_WRITE` makes more paths writable and `TAU_SANDBOX_PROFILE` adds raw
profile rules. The full list of paths, the Git rules and the probe tests are in
[docs/sandbox.md](docs/sandbox.md).

## More

Per-subsystem detail lives in `docs/`:

| Topic | Document |
| --- | --- |
| Images: limits, re-encoding, compaction and resumes | [docs/images.md](docs/images.md) |
| Sandbox: paths, environment, Git, tests | [docs/sandbox.md](docs/sandbox.md) |
| Commands and file mentions | [docs/commands.md](docs/commands.md) |
| Compaction and the context budget | [docs/compaction.md](docs/compaction.md) |
| Project instructions and skills | [docs/instructions.md](docs/instructions.md) |
| Configuration, behaviour limits, peak pricing | [docs/configuration.md](docs/configuration.md) |
| Sessions, transcript records and resume | [docs/sessions.md](docs/sessions.md) |

## License

MIT — see [LICENSE](LICENSE).
