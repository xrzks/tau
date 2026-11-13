# tau

A terminal assistant for quick questions, in Go, built for DeepSeek. Start tau,
ask something, and it works for a moment — thinks, runs a command, reads a file,
looks something up — then answers. The question and the answer stay in your
terminal's scrollback like the output of any other command.

tau can **read** the directory you start it in (unless you pass `--no-cwd`) and
**write** only to a scratch directory of its own. It does not edit your files.

Its tools are `bash` (run in the scratch directory), `read`, `grep` and `glob`
(through ripgrep, when it is installed), `write` (scratch only), `search` and
`fetch` against the DeepSeek web APIs, and `ask`, which puts a clarifying
question to you as a small form. Read-only calls in one step run at the same
time. The chat transport uses the OpenAI `chat/completions` wire format; this is
not a multi-provider client.

## Build

Requires Go, [just](https://github.com/casey/just), and macOS, whose Seatbelt
sandbox tau uses to confine itself.

```sh
just build           # builds bin/tau
./bin/tau
```

To install, copy `bin/tau` anywhere on `PATH`; it is one self-contained binary,
and the sandboxed copy it launches is itself. `go install` works too.

## Usage

Set `DEEPSEEK_API_KEY` to your DeepSeek API key, then:

```
tau                              # a prompt appears; ask, read the answer, ask a follow-up
tau how do I list open ports     # sends the question first, then stays open for follow-ups
cat err.log | tau why does this fail   # stdin is attached; the answer goes to stdout
tau -c                           # continue the newest session from this directory
tau --no-cwd                     # the current directory's contents are hidden from tau
tau -e high                      # think harder (low, high or max; default low)
```

With a terminal on both stdin and stdout, tau opens its prompt inline, under
your shell line: no full-screen takeover. While it works you see one status line
(`thinking`, `bash: uname -a`, `fetch: go.dev/doc`), which gives way to the
answer as it streams. The finished answer is printed into the scrollback as
rendered Markdown, and the prompt comes back for a follow-up in the same
conversation.

With piped input or output, tau answers once and exits. Piped stdin is attached
to the question in a `<stdin>` block, or is the question when there are no
words. The answer goes to stdout as plain Markdown; a status line goes to stderr
only when stderr is a terminal. Exit codes: `0` clean, `1` run failed, `2` usage
or environment error, `130` interrupted.

Flags are `-c`/`--continue`, `-e`/`--reasoning-effort`, `--model` and
`--base-url`. Launcher flags precede them and are described under
[Sandbox](#sandbox).

### Keys and commands

| Key / command                        | Effect                                                     |
| ------------------------------------ | ---------------------------------------------------------- |
| `enter`                              | send the question                                          |
| `shift+enter`, `alt+enter`, `ctrl+j` | insert a newline                                           |
| `esc`                                | interrupt the run, else clear the prompt                   |
| `ctrl+c`                             | interrupt the run, else clear the prompt, else quit        |
| `ctrl+d`                             | quit, on an empty prompt                                   |
| `ctrl+t`                             | cycle the thinking level for the next question, and say so |
| `/new [question]`                    | start a fresh conversation, optionally with a question     |
| `/exit`, `/quit`                     | quit                                                       |

While the `ask` form is open it owns the keyboard; `esc` dismisses it unanswered
and `ctrl+c` interrupts the run. Your answers are echoed into the scrollback.

## Scratch

Each session has its own scratch directory,
`~/.local/state/tau/scratch/<session-id>/`. `bash` runs there and `write` only
writes there, so the model can try code, download and convert files, or draw a
plot, and point you at the absolute path of anything worth keeping. Scratch
directories outlive their session; one untouched for 30 days, or left empty for
an hour, is removed the next time tau starts.

## Sandbox

tau runs itself under a macOS Seatbelt profile (`sandbox-exec`): the process you
start applies the profile to a second copy of itself and runs that as its child.
If `sandbox-exec` is missing, as on Linux, tau stops rather than run unconfined.
`--no-sandbox` is the one deliberate way out; the session records it and says so.

Writes are fenced: only tau's state directory (transcripts and scratch),
`/tmp` and the other temporary folders, and the caches the host's tools use
(`~/Library/Caches`, `~/.cache`, Go's module cache, `~/.npm` and so on) are
writable. The directory you start tau in is read-only, as is the rest of
`$HOME`.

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

| Topic | Document |
| --- | --- |
| Configuration and behaviour limits | [docs/configuration.md](docs/configuration.md) |
| Sandbox: paths, environment, tests | [docs/sandbox.md](docs/sandbox.md) |
| Sessions and transcript records | [docs/sessions.md](docs/sessions.md) |
| Images: limits and re-encoding | [docs/images.md](docs/images.md) |

## License

MIT — see [LICENSE](LICENSE).
