# tau

A minimal terminal coding agent in Go, built for DeepSeek. It streams a model
response and runs `read`, `write`, `edit` and `bash` in your working directory,
plus `search` and `fetch` against the DeepSeek web APIs. `ask` puts a question
form to you in place of the prompt — one choice, a multiple choice, free text or
a yes/no, or several of those in a row — and the run waits for the answer. The
chat transport uses the OpenAI `chat/completions` wire format; this is not a
multi-provider client.

## Build

Requires Go, [just](https://github.com/casey/just), and rootless Podman on the
host. On macOS, start your Podman machine first.

```sh
just sandbox-image   # once; rebuild when container tools or the Go version change
just build           # builds bin/tau and bin/tau-linux from the same source
./bin/tau
```

After editing tau, run `just build` again. Startup never compiles code, builds an
image, or falls back to another copy of tau. The image contains only the toolchain
and tools; `bin/tau` mounts its Linux companion into it.

To install, copy **both** `bin/tau` and `bin/tau-linux` into the same directory on
`PATH`. The companion is located beside the actual executable, even if `tau` is
invoked through a symlink or from another project. `go install` or `go run` alone
does not provide the companion; use `--no-sandbox` for those workflows, or build
and run the pair above. The Linux architecture defaults to the host's; override
it at build time with `just arch=amd64 build` if your Podman machine needs it.

## Usage

Set `DEEPSEEK_API_KEY` to your DeepSeek API key, then run:

```
tau                      # interactive TUI
tau -p "fix the tests"   # headless, one turn
tau --continue           # resume the newest session in this directory
tau --resume <id>        # resume a session by its transcript id
```

Flags are `-p`, `-model`, `-base-url`, `-reasoning-effort`, `-context-budget`,
`--continue` and `--resume`. Launcher flags precede them and are
described under "Container boundary".

A failed tool call keeps its call line, marked as failed, plus one hint row;
`ctrl+o` opens the full output of the newest call that has any, and `esc` closes
it. A successful call stays on its call line. In headless mode each call reports
its status on stderr, followed by a short preview or, for a failure, the tail of
its output.

A rate limit, a server error or a connection dropped before the answer starts is
retried up to three times with backoff, honouring `Retry-After`; the wait is
reported as a notice, and a run only fails when the retries do.

Headless mode is selected by passing `-p` with a prompt; a blank prompt is a
usage error that points at the TUI rather than running a turn with nothing in
it. Otherwise tau starts the TUI. The answer goes to stdout and `[tool]` notices
to stderr.
The TUI needs a terminal on stdin, so a script that redirects it gets exit `2`
with a pointer at `-p` instead of a program that waits forever.

Exit codes: `0` clean, `1` run failed, `2` usage or environment error, `130`
interrupted.

### Keys

| Key                                          | Effect                                                       |
| -------------------------------------------- | ------------------------------------------------------------ |
| `enter`                                      | submit the prompt                                            |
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

While the `ask` form is open it owns the keyboard; `esc` dismisses it unanswered
and `ctrl+c` keeps its usual meaning.

## Images

A path in a prompt is ordinary text, not an attachment. When the pixels matter —
a screenshot, a diagram, an error dialog — ask the model to read the path and it
calls `read` on it. PNG and JPEG are supported; the tool recognizes them by their
bytes, so a misleading or missing extension does not matter. The result carries
the picture itself to the model, plus one line naming the format, source
and transmitted dimensions, and whether its EXIF orientation was corrected. When
the two sets of dimensions differ, the transmitted picture was scaled to fit.

```text
Explain the error in this screenshot:
"$HOME/Library/Application Support/com.raycast.macos/clipboard/example.png"
```

The line goes to the model only: neither the TUI nor headless mode prints it, so
a successful image read stays as quiet as any other read and `ctrl+o` is where
the full line goes. Paths are quoted like any other file mention, and spaces or
non-ASCII characters are fine.

Limits, enforced locally before anything is sent:

| Limit | Value |
| --- | --- |
| Source file | 8 MiB, the same cap as any other read |
| Source image | positive dimensions, ≤ 8192 px per side, ≤ 25,000,000 pixels |
| Transmitted image | longest edge ≤ 2048 px, aspect ratio kept, never upscaled |
| Encoded image | ≤ 8 MiB after re-encoding |
| Session images | ≤ 16 occurrences and ≤ 16 MiB of encoded payloads |
| Serialized request | ≤ 40 MiB of JSON, including base64 expansion |

Every image is re-encoded, even when it needs no resizing: PNG stays PNG with
alpha preserved, JPEG is re-encoded at quality 90. EXIF, GPS, thumbnails,
comments and other source metadata are dropped; colour-profile fidelity is not
guaranteed, so do not rely on exact colour for colour-critical work. An
oversized source must be reduced outside tau first, and animated PNG is rejected
rather than silently reduced to its first frame. An image cannot be paged:
supplying `offset` or `limit` to an image read is an error.

Payloads live only in the conversation and in the requests in flight. A session
records the read's own result text — the format, dimensions and source path — and
nothing else about the image, so a resume carries that text without the pixels
instead of silently replaying a path whose contents may have changed. A
compaction shows the summarizer that same line, never the pixels, so visual facts
survive as the summary's words.

A read that would push the session over its image limits first tries one
compaction of older history. If the image still does not fit — no legal
compaction, a failed summary, or a cap that remains crossed — the call fails with
an explanatory result and the model continues without it. Start a new session,
or read fewer or smaller images.

Supported configuration: the default `deepseek-flash` model and the default
`https://api.deepseek.com` endpoint, verified against tool-role image parts and
streaming. Other models or endpoints are not claimed
to accept images; a rejection is reported as a failure with the provider's
category rather than shown as a text-only success. Because the request body can
echo image data, provider error text is withheld for image-bearing requests.

The Raycast clipboard path above works without changes on macOS: the sandbox
mounts that one directory read-only at its real path (see
[Container boundary](#container-boundary)). Everywhere else, a path must already
be reachable inside the boundary — the launch directory, the state directory, or
a path a mount exposes. A read that cannot open a path says so; copying the file
into the project is the portable workaround.

## Container boundary

tau runs its prebuilt Linux companion in rootless Podman. The process you start
resolves the container command and runs Podman as its child, for both TUI and
headless mode, so the pane stays named after tau rather than after the Podman
client Podman re-executes. A missing companion, missing image or unavailable Podman is an
error, never a reason to run unconfined. `--no-sandbox` is the one deliberate way out; it
applies to that invocation only, and the session records it and says so once —
in the transcript under the TUI, on stderr in headless mode. A tau started
inside a container it did not launch — one carrying Podman's or Docker's
marker — has no boundary of tau's own either, and says that instead of passing
the container's for its own — unless `--no-sandbox` says so explicitly, which
then names the reason the flag does.

The launch directory and tau's state directory are writable; `~/.gitconfig` and
`~/.agents/skills` are mounted read-only, and tau itself is the host-built
binary bind-mounted at `/usr/local/bin/tau`. The rest of `$HOME` is an ephemeral
tmpfs, and the rest of the host filesystem, host binaries, the SSH agent and the
container-engine socket are not visible. The root filesystem is read-only, all
capabilities are dropped, `no-new-privileges` is set, SELinux labels are
disabled (`label=disable`) so the host mounts need no relabeling, the process
runs as the host UID and GID, `/tmp` is a tmpfs, and the Go caches sit on named
volumes that survive `--rm`. Container paths equal host paths, so mounts reuse
the paths the agent sees on the host. No ports are published: the container has
outbound network only. A launch directory that contains `$HOME` is refused.

On macOS the Raycast clipboard directory,
`$HOME/Library/Application Support/com.raycast.macos/clipboard`, is also mounted
read-only at the same absolute path, so a path copied from Raycast works as-is.
Absence is silent; a directory that is inaccessible, not a directory, or reached
through a symlink below `$HOME` is skipped with a warning on stderr (and in
`--dry-run`, which prints the mounts without contacting the engine). The whole
directory becomes readable by every tool, including unrelated clipboard history:
read-only prevents modification, not disclosure. A workdir or state directory at
or inside that clipboard directory is refused at planning time rather than
granting it write access. No other Raycast or `Library` path is mounted, and
this applies to `--tmp` launches too. The mount uses the canonical `$HOME`, so a
path spelled through a home-directory alias may not resolve; symlinks *inside*
the clipboard authorize no extra mount, and a target outside it fails with the
normal read error.

The boundary protects the host, not the credential: `DEEPSEEK_API_KEY` is in the
container's environment, so a prompt-injected `bash` command can print it.
Keeping the key on the host and proxying the API would close that; it is not
built.

The environment is a short allowlist, not a copy of the host's: `COLORTERM`,
`NO_COLOR`, `LANG`, `LC_ALL`, `TZ`, the model settings (`TAU_MODEL`,
`TAU_BASE_URL`, `TAU_REASONING_EFFORT`, `TAU_SYSTEM_PROMPT_FILE`),
`DEEPSEEK_API_KEY`, `GH_TOKEN`, `GITHUB_TOKEN`, plus whatever `TAU_SANDBOX_ENV`
names. `XDG_STATE_HOME` is set, not forwarded, to the resolved parent of the
mounted state directory, so transcripts land in the mount even when the
host path contains a symlink. `TAU_SYSTEM_PROMPT_FILE` is forwarded unchanged, so the file is readable
only if it lies under a mounted path. `TERM` is rewritten to `xterm-256color`
(or kept as `dumb`) because the pty belongs to Podman and the image carries
Debian's minimal terminfo, which has no entry for kitty, ghostty, wezterm,
alacritty or `tmux-256color`; advertising a base the image knows lets
`COLORTERM` carry the truecolor bit instead of tau guessing at a screen it
cannot query.

`--tmp [DIR]` runs tau from a scratch directory (default
`${TMPDIR:-/tmp}/tau-scratch`) and does not mount the host launch directory at
all, which suits clean experiments. `--dry-run` prints the planned Podman
command without building anything or contacting the engine. `TAU_SANDBOX_ARGS`
supplies raw Podman options, so it can weaken the boundary deliberately, e.g.
`TAU_SANDBOX_ARGS="--network=none"`.

`just sandbox-image` builds `localhost/tau:latest`, taking the Go version from
`go.mod`. Rebuild it when the Containerfile or Go version changes; tau source
changes need only `just build`. Every normal launch checks that the image exists,
and Podman is told never to pull, so a missing image is an error rather than a
download. Running an installed pair needs neither Go nor a source checkout on the
host.

There is no runtime source discovery, binary cache, automatic build, or image-baked
agent. The old `--build` flag and `TAUBUBBLE_*`, `TAU_SANDBOX_SRC`, and
`TAU_SANDBOX_GOARCH` settings are no longer supported.

Git metadata is resolved on the host before mounts are constructed and is
mounted **read-only**: the repository's `.git`, and for a linked worktree or a
nested launch the common directory or ancestor metadata that discovery needs.
Ordinary checkouts, linked worktrees, and launches from nested directories all
keep their index, objects, refs, hooks, and config readable, so `status`, `log`,
`diff`, `ls-files`, and the file picker work. A nested launch exposes the
ancestor's Git metadata and its `AGENTS.md` files, **not** its other working
files. Guidance loads from the project root down, so those files are mounted
individually and read-only; a symlinked one is left out with a warning, because
it could point anywhere on the host.

The mount is the protection rather than a list of protected paths: hooks,
`core.pager` and `core.fsmonitor` in config, `core.hooksPath`, and config
`include.path` and `includeIf` targets cannot be modified, renamed, or created
from inside, because bind mounts cannot be written. The launcher resolves the
effective `core.hooksPath` and every include target on the host, following the
include chain and its conditions; one that lands in the writable launch or state
directory is mounted read-only at its real path, and a missing or symlinked one
there refuses the launch rather than leaving a writable hook or include behind.
A bare repository has no working tree, so it has nothing to write and the launch
directory itself is mounted read-only. **Staging and committing happen on the
host**; `git add` fails at the read-only index.
`GIT_DISCOVERY_ACROSS_FILESYSTEM=1` keeps discovery working across the bind
mounts, `GIT_OPTIONAL_LOCKS=0` stops Git from attempting the index refresh it
cannot write, and `safe.directory=*` skips the ownership check the mounts would
otherwise fail.

Existing `.env` and `.env.*` files directly in the launch directory are masked
as empty read-only files, because they are secrets tau has no business reading.
`.example`, `.sample`, and `.template` suffixes are left alone; nested and newly
created files are not masked.

### Sandbox tests

The default suite checks the exact Podman arguments using isolated Git fixtures;
it requires Git but never invokes Podman or compiles anything:

```sh
go test ./...
go test ./internal/sandbox -run TestPlan -v
```

For actual mount isolation, run this **on the host** with a working rootless
Podman installation and an already-built `localhost/tau:latest` image:

```sh
TAU_SANDBOX_TEST_PODMAN=1 go test ./internal/sandbox -run TestPodman -count=1 -v
```

The integration suite uses temporary repositories and an isolated home/state,
replaces tau's entrypoint with a shell probe, and neither pulls nor builds an
image or binary. A fixture file stands in for the companion mount. It checks ordinary and
linked checkouts at root and nested launch paths: Git metadata cannot be
modified, removed, or added to, staging is refused, the read path still works,
expected writable paths work, environment files are masked, and unrelated host
files remain invisible. Without the opt-in variable it is skipped; when
explicitly enabled, missing Podman or a missing image is a failure.

## Commands

A prompt that starts with `/` is read as a command. Commands are TUI-only;
headless mode takes the prompt literally. Typing `/` opens a completion menu
above the prompt: Tab accepts the highlighted name and the arrow keys move the
highlight. Enter submits only the text already in the prompt; it never accepts a
completion or runs a partially typed command.

A command consumes only the words it understands; anything after them is sent
to the model as the prompt. So `/ro explore the repo` switches read-only mode
and sends "explore the repo".

| Command                | Effect                                                               |
| ---------------------- | -------------------------------------------------------------------- |
| `/new [prompt]`        | starts a new context: forgets the conversation and clears the screen |
| `/compact [prompt]`    | summarizes the older messages, then sends the prompt                 |
| `/ro [prompt]`         | toggles read-only mode, then sends the prompt                        |
| `/ro:on [prompt]`      | switches read-only mode on, then sends the prompt                    |
| `/ro:off [prompt]`     | switches read-only mode off, then sends the prompt                   |
| `/skill`               | lists the skills under `~/.agents/skills/`                           |
| `/skill:<name> [task]` | runs a skill: its `SKILL.md` is sent as the turn                     |
| `/resume`              | picks a session recorded in this directory and switches to it        |

Arguments follow a colon rather than a space, so the rest of the line is
unambiguously the prompt: `/skill:plan implement the parser` runs the plan skill
with "implement the parser", and `/ro:on review this` switches the mode and
sends "review this". `/skill` completes skill names after the colon, and `/ro`
offers the mode that is *not* current, so the suggestion is never a no-op.

`/ro` with no arguments toggles the mode; `/ro:on` and `/ro:off` set it
explicitly and are safe to repeat. ctrl+r toggles it too, without typing a
command. The mode only changes while the TUI is idle: a running turn keeps the
posture it started with, so ctrl+r mid-run leaves the mode alone. The mode is a
session property: `/new` keeps it, a fresh restart clears it, and a resumed
session restores it; the status line shows `read-only` while it is on. Every
flip is announced to the model as a `system` message at the start of the next
turn, so a switch made mid-conversation does not have to be inferred from a
rebuilt prompt.
Read-only is enforced, not asked for: `write` and `edit` are withheld
and refused, and every `bash` call is spawned inside
`bwrap --ro-bind / / --dev /dev --die-with-parent`, so the working tree cannot be
written from inside it (including `/tmp`, which means commands that need scratch
space fail). The sandbox needs `bwrap` on `PATH`; without it `/ro` is refused,
prompt included, rather than offering a weaker guarantee. The image installs
it.

Anything else beginning with a slash is sent to the model as ordinary text, so a
path or a shell line is still a prompt.

## Compaction

The context a model can read is finite. When the conversation outgrows it, tau
summarizes the older messages and keeps the recent ones verbatim, so one session
can outlast one context window. The summary arrives as a `system` message; the
model reads it as the harness's account of what happened, not as the user's
words.

This happens on its own. The provider reports the size of every prompt, and once
that crosses three quarters of `TAU_CONTEXT_BUDGET` the next request carries a
summary instead of the whole history. If a request is still rejected as too
long, tau compacts and retries the same step once; a second rejection is
reported, because a summary that bought nothing will not buy anything. `/compact`
does the same thing on demand and can be followed by a prompt, exactly like
`/ro`. Each compaction leaves a notice in the transcript, and the scrollback
keeps what the user watched: only the model's context shrinks.

Two things are never cut apart. An assistant message that issued tool calls
stays with the results of those calls, so the pair is either summarized together
or kept together, and a cut never lands between a call and its result: it takes
the latest boundary that leaves every call in the summarized part answered. A
long turn reaches such a boundary between one batch of results and the next, so
one "implement this" turn can compact as it goes instead of filling the context
with tool calls that are already finished. A transcript with no boundary left is
what makes tau report `session full, start a new one` instead.

The request that started the turn a cut lands in is not summarized. tau keeps it
after the summary, word for word, and says so, so the model reads its
requirements in the user's own words and gives them precedence where the summary
and they disagree. A turn that begins after that carries its own user message,
and the previous one joins the history like any other message.

Compaction loses a fact once, not once per round. A harness note — an earlier
summary above all — reaches the summarizer whole rather than clipped, so each
round merges the last summary instead of wearing its tail away. A long user or
assistant message keeps both ends and drops its middle, because a request states
its goal first and its constraints last.

The summarizer is the same provider at `low` effort and with no tools, and its
own text never appears in the transcript. A head too large for one request is
folded in windows, so summarizing cannot itself hit the limit it was called to
relieve.

## File mentions

Typing `@` in the prompt opens a fuzzy file picker: the letters typed after the
`@` filter paths from the working directory by subsequence, the arrow keys move
the highlight, and Tab inserts the highlighted path as `@path`. Enter submits
the prompt as typed without completing the mention, even while files are
loading. Paths load in the background, with a loading row while discovery runs.
In Git repositories the list includes tracked and non-ignored untracked files
under the working directory, respecting `.gitignore`, `.git/info/exclude`, and
global Git excludes. Outside Git (or when Git is unavailable), it falls back to
a directory walk. Hidden directories and `node_modules` are left out in either
case. Reopening the picker refreshes the list so newly created files appear.

## Project instructions

Tau reads project guidance from `AGENTS.md` files. The convention is one
filename and no other: a root file plus, optionally, one in any subdirectory.

At startup tau loads `AGENTS.md` from the project root down to the working
directory, where the project root is the nearest directory at or above it
holding a `.git` entry (without one, the working directory is the root). Those
files are added to the system prompt in that order. Launched from a nested
directory, the sandbox mounts the ancestor files read-only, so the guidance
above the working directory loads there too. During a run, an `AGENTS.md`
in a subdirectory loads the first time a tool names a path under that
directory: `read`, `write` and `edit` are the signals, and `bash` is not parsed
for paths, so reading the file is how a turn asks for it. The new guidance
arrives as a system message after the turn's tool results. Every file that
loads is reported once as a notice: at startup for the up-front files, and when
it arrives for a scoped one. `/new` reads the up-front files again, so guidance
edited during a session takes effect, and reports them again in the cleared
transcript.

Guidance is framed as guidance in every case: it applies to the work, cannot
override the user's request, tau's own rules or a safety decision, and where two
files disagree the one nearer the working directory wins. Only paths inside the
working directory load anything, so a read from elsewhere in the filesystem
brings in no instructions.

| Limit | Value |
| --- | --- |
| One `AGENTS.md` | 16 KiB; the rest is cut and the model is told so |
| All `AGENTS.md` in one session | 32 KiB; later files are named but not loaded |

A new agent, including a new session in the same process, loads the guidance
again. Empty files are ignored, a missing file is not an error, and a resumed
session keeps the notes it already recorded.

## Skills

At startup tau reads the skills under `~/.agents/skills/`, the cross-client
Agent Skills layout. Each skill is a directory holding a `SKILL.md` with YAML
frontmatter:

```markdown
---
name: release-notes
description: Write release notes from the commits since the last tag.
---

Read the git log, group the commits and write the notes.
```

Every skill's name, description and path are added to the system prompt; the
model reads the `SKILL.md` itself when a task matches. `/skill:<name>` skips
that guess: it sends the file as the turn, so the instructions are the task. A
subdirectory without a readable `SKILL.md` is skipped, the directory name stands
in for a missing `name`, and only the top level is scanned. A missing skills
directory is not an error.

## Configuration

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
| `TAU_REASONING_EFFORT`   | `high` (one of `low`, `high`, `max`) |
| `TAU_BASE_URL`           | `https://api.deepseek.com`           |
| `TAU_CONTEXT_BUDGET`     | `512000` tokens, the model's window  |
| `TAU_SYSTEM_PROMPT_FILE` | built-in prompt                      |

### Advanced: custom endpoints

`-base-url` / `TAU_BASE_URL` is an escape hatch for proxies and compatible test
servers, not a provider selector. It changes the base URL for **all three**
APIs: chat completions, search and fetch. Tau still sends the value of
`DEEPSEEK_API_KEY` as the bearer credential to that endpoint, so only point it
at a server you trust. A custom endpoint must support DeepSeek's search and
fetch APIs for those tools to work; OpenAI-compatible chat alone is not enough.
Model and reasoning settings are passed through without adapting them to other
providers.

## Behaviour

- Assistant replies are rendered as Markdown with glamour: headings, emphasis,
  inline and fenced code, lists, quotes, rules, tables, links and images, with
  HTML reduced to its text. User prompts and tool output stay literal.
- `internal/agent` runs one step at a time: stream a generation, then run each
  tool call. It stops at 200 steps.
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
  failed or rejected read attaches no pixels. See [Images](#images).
- There are no approval prompts or path confinement: the container is the
  boundary. A conversation that outgrows the model's context is summarized
  rather than dropped; see [Compaction](#compaction).

## DeepSeek peak pricing

For DeepSeek models, the footer shows the window end in Swiss time, e.g.
`peak · off-peak at 05:00` (or `11:00`; `06:00` and `12:00` in summer), in Rose
Pine Love only during peak pricing. Peak windows are Monday–Friday **UTC**,
01:00–04:00 and 06:00–10:00 (end exclusive). Chinese public holidays are not
accounted for, so the indicator still shows peak on a holiday.

## Sessions

Every run that reaches a message writes its transcript to
`$XDG_STATE_HOME/tau/sessions/` (by default `~/.local/state/tau/sessions/`) as
one file per session, `YYYYMMDDTHHMMSS.mmm-<pid>.jsonl`, named by the process
that created it. A run that never sends a message is not persisted and leaves
no file; a resumed session appends to the file it adopted. One record per line.
The first line is a `meta` record with the run's fixed inputs — effort, argv,
the context budget and the read-only posture, plus `base_url` or `no_sandbox`
when either applies — and with the context that names the session (`v`, `sid`,
`model`, `cwd`, `ts`). Every later line is a bare message or event, because none
of that changes between records:

```json
{"v":2,"seq":1,"ts":"2026-10-28T12:00:00.123Z","sid":"20261028T120000.123-4821","model":"deepseek-flash","cwd":"/work","type":"meta","effort":"high","argv":["tau"],"read_only":false,"context_budget":512000}
{"seq":2,"role":"user","text":"fix the tests"}
{"seq":3,"ts":"2026-10-28T12:00:02.510Z","role":"assistant","calls":[{"id":"call_1","name":"read","args":{"path":"x.go"}}],"usage":{"in":1200,"out":34,"cache_read":900}}
{"seq":4,"role":"tool","call":"call_1","out":"package x\n..."}
{"seq":5,"ts":"2026-10-28T12:00:03.900Z","role":"assistant","text":"done","usage":{"in":1400,"out":20,"cache_read":1100}}
```

`seq` counts every record in the file, so a gap means lines were lost. `ts` is
RFC 3339 UTC with milliseconds and sorts as a string; it marks the step
boundaries, which is where the wall clock measures something, so the header, an
assistant record and a `type` record carry it and a prompt or a result does not.
`usage` sits on the assistant record it paid for and counts the whole prompt, so
sum it, never diff it. A tool message holds one result, so the result rides on
the record: `call` is the id it answers, `out` its text, `err` and `intr` the
flags. A message that carries several results keeps a `results` array.

A transcript is an account of the work, not a copy of everything it printed: a
tool result keeps a 1 KiB head and tail with a `[tau: transcript keeps 1024 of N
bytes]` marker, so a resume reads what a command did without the file growing to
the size of its output. The context the model sees during the run is never
clipped.

```sh
# tokens and spend per session, from any mix of files
jq -s 'group_by(.sid // "")[] | {(.[0].sid): {in: (map(.usage.in // 0)|add), out: (map(.usage.out // 0)|add)}}' *.jsonl
# every shell command the model ran
jq -r 'select(.role=="assistant") | .calls[]? | select(.name=="bash") | .args.command' *.jsonl
# failed tool calls
jq -r 'select(.role=="tool" and .err) | .call + ": " + .out' *.jsonl
```

`type` marks the records that are not messages: `meta`, `new`, `config` and
`compact`. `role` marks the rest, so `jq 'select(.role)'` yields just the
conversation. A `type: "new"` record is the `/new` boundary: the file keeps the
earlier context, but a replay starts again there. A `type: "config"` record
carries a runtime change to `effort` or `read_only` (the TUI's ctrl+t and
ctrl+r), and the record written when a process resumes a session also carries
the new `base_url`, `context_budget` and `resumed: true` (the header already
names the model and working directory).

A compaction writes a `type: "compact"` record with `removed` and `kept` counts,
the actual replacement `summary`, and `task: true` when the user message that
started the turn stayed verbatim after the summary. The file keeps every
message, and the marker is enough to rebuild the model's exact active context,
not merely its size. A transcript whose compaction predates the summary cannot
be resumed exactly, and tau says so rather than guessing.

An interrupted call is recorded with `err: true` and `intr: true`, so it stays
distinguishable from a tool that failed. If the process died before
writing a result at all, resume closes the call with an interrupted result and
appends that repair before continuing.

Resuming appends to the existing file: the original `meta` line stays first,
the `sid` stays the same, and `seq` continues. `--continue` picks the newest
session recorded in the current directory; `--resume <id>` names a transcript by
its file stem (`20261028T120000.123-4821`) or a unique prefix. Both work in the
TUI and headless (`-p`) mode. The resumed session's last reasoning effort and
read-only posture are restored; `model`, `base_url` and `context_budget` come
from the new invocation. In the TUI, `/resume` opens a menu of the sessions
recorded in the current directory, newest first, each row the id followed by the
prompt that opened the context; the arrows move and enter writes the chosen id
into the prompt, where a second enter switches to that session. `/resume <id>`
does the same in one step, with the same unique-prefix matching as `--resume`.
The picker refreshes each time it opens, but does not rescan while you type an
id. Switching closes the transcript this process was appending to and redraws
the conversation from the chosen one, so the next turn continues it. A failed
switch leaves the current conversation and its runtime configuration unchanged.
A transcript whose records predate the
session header, or whose compactions predate the summary, cannot be replayed and
is left out of the menu. A transcript written by an earlier tau still reads: the
reader takes both this layout and the version 1 records that repeated the
context on every line.

A transcript has one writer at a time. Both fresh and resumed sessions hold an
exclusive file lock until they close; trying to resume an active session fails
with `session is already in use`, including when it is the current session in
the same process. Resume acquires the lock before reading or repairing the file.
The operating system releases the lock if the owning process exits or crashes.

A transcript keeps no image data. The read's result text names the picture, its
dimensions and its source, and a resume carries that text without the pixels,
so a path whose contents changed since is never silently replayed.

A failure to create a fresh transcript or append during a run is not fatal.
Opening or preparing a resumed transcript must succeed before the session is
adopted. Transcripts are never pruned.

## License

MIT — see [LICENSE](LICENSE).
