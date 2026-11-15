# Configuration

Tau uses DeepSeek, with `deepseek-flash` as the default model and `low`
reasoning effort, because a quick question wants a quick answer. Raise it with
`-e high` or `-e max`, or with ctrl+t at the prompt, which cycles the level
(`low`, `high`, `max`) for the next question and notes the new level in the
scrollback. `DEEPSEEK_API_KEY` is the only API credential setting; there are no
provider-specific fallbacks. Use `--model` / `TAU_MODEL` to select a DeepSeek
model.

Flags override the environment, which overrides the defaults.

| Variable                 | Default                              |
| ------------------------ | ------------------------------------ |
| `DEEPSEEK_API_KEY`       | required                             |
| `TAU_MODEL`              | `deepseek-flash`                     |
| `TAU_REASONING_EFFORT`   | `low` (one of `low`, `high`, `max`)  |
| `TAU_BASE_URL`           | `https://api.deepseek.com`           |
| `TAU_SYSTEM_PROMPT_FILE` | built-in prompt                      |
| `TAU_BASH_ENV`           | none (see [Sandbox](sandbox.md#environment)) |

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
- Text the model writes before it calls a tool is printed ahead of the final
  answer, so nothing it said is lost; the system prompt asks it not to narrate.
  Each tool call is printed into the scrollback as it starts, as its name and
  one-line summary cut to the terminal's width; consecutive calls form one
  block, set off from the text around it by a blank line. Their results are
  not shown.
- `internal/agent` runs one step at a time: stream a generation, then run the
  tool calls. A run of consecutive calls that change nothing — `read`, `grep`,
  `glob`, `search` and `fetch` — executes at once, eight at a time, and their
  results still enter the transcript in call order; `write`, the other edit
  tools, `bash` and `ask` run one by one. It stops at 200 steps.
- `grep` and `glob` run ripgrep (`rg --json`, `rg --files`) with
  `--no-config`, so they honour `.gitignore` and skip hidden files. They are only
  offered when `rg` is on `PATH`. `grep` returns `path:line:col: text` rows,
  100 by default and at most 1000, each line clipped to 300 characters; `glob`
  returns up to 500 paths by default and at most 5000.
- `bash` runs in the session's scratch directory, created on first use.
  `write` writes a scratch file directly and stages any other file as an edit;
  a relative path is relative to the launch directory, or to scratch in a
  read-only session, where `write` refuses anything outside scratch.
- `replace` lists files with `rg --files` (so `.gitignore` applies, and a
  staged file not yet on disk is included), matches with Go's RE2 syntax, and
  reads at most 20 000 files per call. Binary files and files over 8 MiB are
  skipped and counted. `edit` gives text written with `\n` the `\r\n` endings
  of a file that uses them, and so does `write` with `content`.
- Tool output is capped at 64 KiB, keeping the head and tail. Tool calls time
  out after 120 s; `bash` can override that per call with `timeout_ms`, clamped
  to one second up to ten minutes. A stream that goes silent for 90 s fails the
  run. `ask` is the one call without a deadline: it ends when you answer,
  dismiss it with esc, or cancel the run. Only the prompt offers it — a one-shot
  answer has no prompt to draw a form in, so piped runs never see the tool.
  Under `--review each` the edit tools wait on you the same way.
- Incoming model streams are capped at 1 MiB per SSE line (including line
  endings), 4 MiB per event data payload, and 8 MiB of arguments per tool call.
  Each stream allows at most 128 tool calls and 32 MiB of total arguments.
  Exceeding a limit fails the stream without executing its buffered calls.
- Images read through `read` are normalized before they are sent: orientation
  applied, longest edge capped at 2048 px with a high-quality filter, then
  re-encoded in their own format. Only one image is decoded at a time, and a
  failed or rejected read attaches no pixels. See [Images](images.md).
- Approval covers edits only: every staged change to a project file waits for
  your `y` in the `/apply` panel (or `--yes`). Everything else is bounded by the
  [sandbox](sandbox.md), not by prompts.
- Nothing is summarized behind your back. A conversation that outgrows the
  model's context ends its run with `the conversation is full; /new starts a
  fresh one`.
