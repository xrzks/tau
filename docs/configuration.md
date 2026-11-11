# Configuration

Tau uses DeepSeek, with `deepseek-flash` as the default model and `high`
reasoning effort. `DEEPSEEK_API_KEY` is the only API credential setting; there
are no provider-specific fallbacks. Use `-model` / `TAU_MODEL` to select a
DeepSeek model.

Flags override the environment, which overrides the defaults. In the TUI,
ctrl+t cycles the thinking level (`low`, `high`, `max`) for the next turn while
no run is live; the status line shows the current level.

| Variable                 | Default                              |
| ------------------------ | ------------------------------------ |
| `DEEPSEEK_API_KEY`       | required                             |
| `TAU_MODEL`              | `deepseek-flash`                     |
| `TAU_COMPACT_MODEL`      | the `TAU_MODEL` value                |
| `TAU_REASONING_EFFORT`   | `high` (one of `low`, `high`, `max`) |
| `TAU_BASE_URL`           | `https://api.deepseek.com`           |
| `TAU_CONTEXT_BUDGET`     | `512000` tokens, the model's window  |
| `TAU_SYSTEM_PROMPT_FILE` | built-in prompt                      |
| `TAU_BASH_ENV`           | none (see [Sandbox](sandbox.md#environment)) |

## Advanced: custom endpoints

`-base-url` / `TAU_BASE_URL` is an escape hatch for proxies and compatible test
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

- Assistant replies are rendered as Markdown with glamour: headings, emphasis,
  inline and fenced code, lists, quotes, rules, tables, links and images, with
  HTML reduced to its text. User prompts and tool output stay literal.
- `internal/agent` runs one step at a time: stream a generation, then run the
  tool calls. A run of consecutive calls that change nothing — `read`, `grep`,
  `glob`, `search`, `fetch` and `task` — executes at once, eight at a time, and
  their results still enter the transcript in call order; `write`, `edit`,
  `bash` and `ask` run one by one. It stops at 200 steps.
- `grep` and `glob` run ripgrep (`rg --json`, `rg --files`) with
  `--no-config`, so they honour `.gitignore` and skip hidden files. They are only
  offered when `rg` is on `PATH`. `grep` returns `path:line:col: text` rows,
  100 by default and at most 1000, each line clipped to 300 characters; `glob`
  returns up to 500 paths by default and at most 5000.
- `task` runs a subagent: a fresh agent with the same model and effort, its own
  messages, the project guidance, and only `read`, `grep`, `glob`, `search` and
  `fetch`. It sees only the prompt it was given, stops at 50 steps or 15
  minutes, and its final reply is the call's result. Its own calls are neither
  drawn nor recorded in the transcript, and its tokens are not in the footer.
- Tool output is capped at 64 KiB, keeping the head and tail. Tool calls time
  out after 120 s; `bash` can override that per call with `timeout_ms`, clamped
  to one second up to ten minutes. A stream that goes silent for 90 s fails the
  run. `ask` is the one call without a deadline: it ends when you answer,
  dismiss it with esc, or cancel the run. Only the TUI offers it — a headless
  run has no prompt to draw a form in, so `tau -p` never sees the tool.
- Incoming model streams are capped at 1 MiB per SSE line (including line
  endings), 4 MiB per event data payload, and 8 MiB of arguments per tool call.
  Each stream allows at most 128 tool calls and 32 MiB of total arguments.
  Exceeding a limit fails the stream without executing its buffered calls.
- Images read through `read` are normalized before they are sent: orientation
  applied, longest edge capped at 2048 px with a high-quality filter, then
  re-encoded in their own format. Only one image is decoded at a time, and a
  failed or rejected read attaches no pixels. See [Images](images.md).
- There are no approval prompts or path confinement in tau itself: the
  [sandbox](sandbox.md) is the boundary. A conversation that outgrows the model's context is summarized
  rather than dropped; see [Compaction](compaction.md).

## DeepSeek peak pricing

For DeepSeek models, the footer shows the window end in Swiss time, e.g.
`peak · off-peak at 05:00` (or `11:00`; `06:00` and `12:00` in summer), in Rose
Pine Love only during peak pricing. Peak windows are Monday–Friday **UTC**,
01:00–04:00 and 06:00–10:00 (end exclusive). Chinese public holidays are not
accounted for, so the indicator still shows peak on a holiday.
