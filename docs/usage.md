# Usage

Its tools are `bash` (run in the launch directory), `read`, `grep` and `glob`
(through ripgrep, when it is installed), `edit` and `write`, `search` and
`fetch` against the DeepSeek web APIs, and `ask`, which puts a clarifying
question to you as a small form. To show it an image, give it the path of a PNG
or JPEG and ask it to read it.

## While it works

The prompt stays open. `enter` steers the run: the model reads your message as
soon as its current tool calls are answered, and goes on from there. `tab`
queues a follow-up instead, sent once the run ends. Both wait under the status
line (`↳ steering: …`, `↳ queued: …`), and an interrupt or a failed run puts
whatever was not sent back in the prompt.

The share at the end of the prompt is how full the model's context is; it turns
to a warning colour at 80%. `/compact [focus]` then has the model summarize the
conversation and continues from that summary. tau never summarizes on its own.

Hold `option` (or `shift`, depending on the terminal) to select text with the
mouse.

## Piped

With piped input or output, tau answers once and exits. Piped stdin is attached
to the question in a `<stdin>` block, or is the question when there are no
words. The answer goes to stdout as plain Markdown. The files the run changed
are listed on stderr (`tau: changed M main.go`); use git to undo them.

## Arguments

`--draft <text>` opens the prompt with the text already in it, unsent, for
editors and scripts that hand tau some context to finish the question from. It
needs a terminal and takes no question.

`--no-tools` offers the model no tools at all: it answers from what it knows and
what the question holds, and the launch directory stays read-only. Use it for
one-shot transformations whose output another program parses, such as
`printf '%s' "$code" | tau --no-tools 'add type hints; reply with one code block'`.

`--web` offers only `search` and `fetch`: the model can look things up but not
run commands or read files, and the launch directory stays read-only. Combine it
with `--no-cwd` for a lookup that sees nothing local, as a launcher would:
`echo 'latest go release' | tau --no-cwd --web`.

`--math` writes the LaTeX in a piped answer as Unicode, as the prompt shows it,
for a program that renders the Markdown but not the math: `$\pi r^2$` becomes
`πr²`, escaped as Markdown, and a formula on lines of its own is laid out in two
dimensions in a fenced block with the info string `formula`. Text goes out as it
comes, except a line from its first `$`, `\` or backtick until it ends, and a
display formula until it closes.

Options come before the question: its first word ends them, so
`tau what does grep -c do` asks about `-c` rather than continuing a session. Put
`--` in front of a question that starts with a dash: `tau -- -x means?`.

## Keys and commands

| Key / command                        | Effect                                                                                        |
| ------------------------------------ | --------------------------------------------------------------------------------------------- |
| `enter`                              | send the question; during a run, steer it                                                     |
| `tab`                                | during a run, queue a follow-up for when it ends                                              |
| `shift+enter`, `alt+enter`, `ctrl+j` | insert a newline                                                                              |
| `esc`                                | interrupt the run, else clear the prompt                                                      |
| `ctrl+c`                             | clear the prompt, else interrupt the run, else quit                                           |
| `ctrl+d`                             | quit, on an empty prompt                                                                      |
| `ctrl+t`                             | cycle the thinking level for the next question, shown at the end of the prompt                |
| `pgup`, `pgdn`, mouse wheel          | scroll the conversation                                                                       |
| `/new [question]`                    | close this session and start a new one, optionally with a question; `/resume` has the old one |
| `/compact [focus]`                   | replace the conversation with the model's summary of it, optionally focused                   |
| `/resume`                            | pick a session in this directory to continue                                                  |
| `/changes`                           | keep or revert the files tau changed (see [Edits](edits.md))                                  |
| `/exit`, `/quit`                     | quit                                                                                          |
| `/name [args]`                       | run one of your commands or skills; `/` opens a menu (see [Commands and skills](commands.md)) |
| `@path`                              | name a file or directory; a menu completes it (`tab` takes the choice)                        |

While the `ask` form is open it owns the keyboard; `esc` dismisses it unanswered
and `ctrl+c` interrupts the run. Your answers are echoed into the conversation.

`@` completes the launch directory's files, directories and symlinks fuzzily
(`@revgo` finds `internal/tui/review.go`, `@tui` finds `internal/tui/`); `@~/`,
`@/` and `@../` walk directories instead, one level at a time. `up`/`down` move
through the menu, `tab` or `enter` takes the highlighted path, `esc` closes it.

## Exit status

| Code  | Meaning                                                     |
| ----- | ----------------------------------------------------------- |
| `0`   | success                                                     |
| `1`   | the run failed, or a usage or environment error             |
| `130` | interrupted, terminated (`SIGTERM`) or the terminal hung up |

Errors are printed on stderr as one `error: …` line.

An interrupt, a termination or a hang-up cancels the run in flight and waits a
few seconds for it to stop, so the commands it started end with it.
