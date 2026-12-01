# Configuration

Tau uses DeepSeek, with `deepseek-flash` as the default model and `low`
reasoning effort, because a quick question wants a quick answer. Raise it with
`-e high` or `-e max`, or with ctrl+t at the prompt, which cycles the level
(`low`, `high`, `max`) for the next question; the end of the prompt shows the
level. `DEEPSEEK_API_KEY` is the only API credential setting; there are no
provider-specific fallbacks. Use `--model` / `TAU_MODEL` to select a DeepSeek
model.

Flags override the environment, which overrides the defaults.

| Variable                 | Default                                      |
| ------------------------ | -------------------------------------------- |
| `DEEPSEEK_API_KEY`       | required                                     |
| `TAU_MODEL`              | `deepseek-flash`                             |
| `TAU_REASONING_EFFORT`   | `low` (one of `low`, `high`, `max`)          |
| `TAU_BASE_URL`           | `https://api.deepseek.com`                   |
| `TAU_SYSTEM_PROMPT_FILE` | built-in prompt                              |
| `TAU_BASH_ENV`           | none (see [Sandbox](sandbox.md#environment)) |

## Context

The end of the prompt shows how full the context is, as a share of the
model's context window: the prompt tokens and the completion tokens of the
latest step, as the provider reported them, so it follows the conversation
step by step. It is hidden until the model has answered once, comes back with
a continued or resumed conversation from the usage its transcript recorded,
and is drawn as a warning from 80%. It measures against the million tokens
DeepSeek gives its current models, `deepseek-flash` and `deepseek-v4-pro`.

## Advanced: custom endpoints

`--base-url` / `TAU_BASE_URL` is an escape hatch for proxies and compatible test
servers, not a provider selector. It changes the base URL for **all three**
APIs: chat completions, search and fetch. Tau still sends the value of
`DEEPSEEK_API_KEY` as the bearer credential to that endpoint, so only point it
at a server you trust. A custom endpoint must support DeepSeek's search and
fetch APIs for those tools to work; OpenAI-compatible chat alone is not enough.
Model and reasoning settings are passed through without adapting them to other
providers.

## Retries

A rate limit, a server error or a connection dropped before the answer starts is
retried up to three times with backoff, honouring `Retry-After`; the wait is
reported as a notice, and a run only fails when the retries do.

## Behaviour

- At the prompt, answers are rendered as Markdown with glamour: headings,
  emphasis, inline and fenced code, lists, quotes, rules, tables, links and
  images, with HTML reduced to its text. Questions stay literal. A one-shot
  answer on stdout is the model's Markdown as written.
- LaTeX math in an answer is rendered as Unicode. A formula inside a line,
  `$…$` or `\(…\)`, becomes one line of text (`$x^2 \leq \frac{a}{2}$` reads
  `x² ≤ a/2`). One set on lines of its own, `$$…$$` or `\[…\]`, is laid out in
  two dimensions: fractions stack, a sum takes its limits above and below, and
  matrices, `cases` and `aligned` rows line up in columns between delimiters
  as tall as they are. A `$` opens a formula only before a non-space and
  closes one only after a non-space and before no digit, so `$5 and $10` stays
  text; `\$` is a plain dollar sign, and code is left alone. A formula still
  streaming in shows as written until its end arrives.
- Control characters other than line feeds and tabs are dropped from what the
  model writes, tool summaries, notices and the diffs `/changes` shows, at the
  prompt and on stdout alike: an escape sequence in them, such as one picked up
  from a fetched page, would otherwise drive your terminal.
- Text the model writes before it calls a tool is printed ahead of the final
  answer, as a paragraph of its own, so nothing it said is lost; the system
  prompt asks it not to narrate.
  Each tool call is added to the conversation as it starts, as its name and
  one-line summary cut to the terminal's width; consecutive calls form one
  block, set off from the text around it by a blank line. Their results are
  not shown.
- `internal/agent` runs one step at a time: stream a generation, then run the
  tool calls. A run of consecutive calls that change nothing — `read`, `grep`,
  `glob`, `search` and `fetch` — executes at once, eight at a time, and their
  results still enter the transcript in call order; `edit`, `write`, `bash`
  and `ask` run one by one. It stops at 200 steps.
- `grep` and `glob` run ripgrep (`rg --json`, `rg --files`) with `--no-config`,
  so they honour `.gitignore` and skip hidden files. They are only offered when
  `rg` is on `PATH`. `grep` returns `path:line:col: text` rows, 100 by default
  and at most 1000, each line clipped to 300 characters; `glob` returns up to
  500 paths by default and at most 5000.
- `bash` runs in the launch directory, or in the session's scratch directory
  when the session is read-only or the launch directory is hidden. `edit` and
  `write` write files directly, under the launch directory or in scratch; a
  relative path is relative to the launch directory, or to scratch in a
  read-only session, where they refuse anything outside scratch. `edit` gives
  text written with `\n` the `\r\n` endings of a file that uses them
  throughout, and so does `write`; a file that mixes the two is written as
  given. Neither writes a `.env*` file or anything in a `.git` directory.
- Tool output is capped at 64 KiB, keeping the head and tail. Tool calls time
  out after 120 s; `bash` can override that per call with `timeout_ms`, clamped
  to one second up to ten minutes. A stream that goes silent for 90 s is dropped
  and, if no answer has shown yet, asked again like any dropped connection.
  `ask` is the one call without a deadline: it ends when you answer, dismiss it
  with esc, or cancel the run. Only the prompt offers it — a one-shot answer has
  no prompt to draw a form in, so piped runs never see the tool.
- Incoming model streams are capped at 1 MiB per SSE line (including line
  endings), 4 MiB per event data payload, and 8 MiB of arguments per tool call.
  Each stream allows at most 128 tool calls and 32 MiB of total arguments.
  Exceeding a limit fails the stream without executing its buffered calls.
- Images read through `read` are normalized before they are sent: orientation
  applied, longest edge capped at 2048 px with a high-quality filter, then
  re-encoded in their own format. Only one image is decoded at a time, and a
  failed or rejected read attaches no pixels.
- Nothing waits on approval: changes land as they are made, bounded by the
  [sandbox](sandbox.md), and after the turn you keep or revert each file with
  `/changes`. The snapshots that make that possible skip a launch directory with
  more than 20 000 files, and give up on one that takes over 30 s to record.
- Nothing is summarized behind your back. `/compact [focus]` summarizes the
  conversation when you ask: the model, offered no tools, writes down the
  goal, the decisions, the files touched and the open threads, steered by the
  focus when one is given, and that summary replaces the conversation, so the
  next question continues from it. The screen and the changes waiting for
  `/changes` are left as they are. A conversation too long to summarize whole
  is offered again with its tool results cut to their head and tail, then
  without its oldest questions, and the summary says what was left out. Typed
  during a run, `/compact` waits for the run to end, and what is typed while
  it compacts waits for the summary. A conversation that outgrows the model's
  context ends its run with `the conversation is full; /compact summarizes
  it, /new starts a fresh one`.
