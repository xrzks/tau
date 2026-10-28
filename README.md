# tau

A minimal terminal coding agent in Go. It streams a model response and runs
`read`, `write`, `edit` and `bash` in your working directory, plus `search` and
`fetch` against the DeepSeek web APIs. It speaks the OpenAI `chat/completions`
wire format and defaults to DeepSeek.

## Build

```
go build -o tau ./cmd/tau
```

## Usage

```
tau                      # interactive TUI
tau -p "fix the tests"   # headless, one turn
tau -p "..." --debug     # also log under $XDG_STATE_HOME/tau/logs/
```

Flags are `-p`, `-model`, `-base-url`, `-reasoning-effort` and `-debug`.
Headless mode is selected by passing `-p`, even with an empty prompt; otherwise
tau starts the TUI. The answer goes to stdout and `[tool]` notices to stderr.

Exit codes: `0` clean, `1` run failed, `2` usage or environment error, `130`
interrupted.

## Container boundary

Run `./taububble` from a project directory to launch tau in rootless Podman.
Build the local image first with `./taububble --build`; rebuild after changing
Go sources or the Containerfile. `TAUBUBBLE_DRYRUN=1 ./taububble` prints the
planned command without building an image or contacting Podman.

The launcher uses a read-only root filesystem, drops all capabilities, and
sets `no-new-privileges`. The launch directory and tau state directory are
writable; `/tmp` and `$HOME` are ephemeral. Go caches use persistent named
volumes. No ports or container-engine socket are exposed by default.

Git metadata is resolved on the host before mounts are constructed. Ordinary
checkouts, linked worktrees, and launches from nested directories retain access
to their index, objects, and refs. External metadata is mounted read-write,
but existing shared hooks, repository config, and `config.worktree` files are
mounted read-only, including those under the shared `worktrees/` directory.
A worktree's `.git` pointer file is read-only too. A nested launch exposes the
ancestor's Git metadata, **not** its other working files.

These are targeted protections, not a Git-operation policy: other metadata
remains writable, and missing hooks/config paths are not protected against
creation. Custom `core.hooksPath` locations and config includes are not covered
by these masks. Existing `.env` and `.env.*` files directly in the launch
directory are masked as empty read-only files, except `.example`, `.sample`,
and `.template` suffixes; nested and newly created files are not masked.
`TAUBUBBLE_ARGS` supplies raw Podman options and can weaken the boundary.

### Launcher tests

The default suite checks exact dry-run arguments using isolated Git fixtures;
it requires Bash and Git but never invokes Podman:

```sh
go test ./...
go test ./tests -run TestTaububbleDryRun -v
```

For actual mount isolation, run this **on the host** with a working rootless
Podman installation and an already-built `localhost/taububble:latest` image:

```sh
TAUBUBBLE_TEST_PODMAN=1 go test ./tests -run TestTaububblePodman -count=1 -v
```

The integration suite uses temporary repositories and an isolated home/state,
replaces tau's entrypoint with a shell probe, and neither pulls nor builds an
image. It checks ordinary and linked checkouts at root and nested launch
paths: hooks/config cannot be modified or removed, staging still works,
expected writable paths work, environment files are masked, and unrelated
host files remain invisible. Without the opt-in variable it is skipped;
when explicitly enabled, missing Podman or a missing image is a failure.

## Commands

A prompt that starts with `/` is a command, and is not sent to the model.
Commands are TUI-only; headless mode takes the prompt literally. Typing `/`
opens a completion menu above the prompt: tab accepts the highlighted name, the
arrow keys move the highlight, and enter completes a partial name before running
it.

| Command                | Effect                                                               |
| ---------------------- | -------------------------------------------------------------------- |
| `/new`                 | starts a new context: forgets the conversation and clears the screen |
| `/skill`               | lists the skills under `~/.agents/skills/`                           |
| `/skill <name> [task]` | runs a skill: its `SKILL.md` is sent as the turn                     |

`/skill` completes skill names after the space, exactly as `/` completes command
names. A task after the name is appended to the skill's instructions, so
`/skill review the last commit` runs the review skill against that commit.

An unknown command leaves a notice in the transcript.

## File mentions

Typing `@` in the prompt opens a fuzzy file picker: the letters typed after the
`@` filter paths from the working directory by subsequence, the arrow keys move
the highlight, and tab or enter inserts the highlighted path as `@path`. Enter
only picks the file; it does not send the prompt. Paths load in the background,
with a loading row while discovery runs. In Git repositories the list includes
tracked and non-ignored untracked files under the working directory, respecting
`.gitignore`, `.git/info/exclude`, and global Git excludes. Outside Git (or when
Git is unavailable), it falls back to a directory walk. Hidden directories and
`node_modules` are left out in either case. Reopening the picker refreshes the
list so newly created files appear.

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
model reads the `SKILL.md` itself when a task matches. `/skill <name>` skips
that guess: it sends the file as the turn, so the instructions are the task. A
subdirectory without a readable `SKILL.md` is skipped, the directory name stands
in for a missing `name`, and only the top level is scanned. A missing skills
directory is not an error.

## Configuration

Flags override the environment, which overrides the defaults.

| Variable                 | Default                              |
| ------------------------ | ------------------------------------ |
| `DEEPSEEK_API_KEY`       | required                             |
| `TAU_MODEL`              | `deepseek-flash`                     |
| `TAU_REASONING_EFFORT`   | `high` (one of `low`, `high`, `max`) |
| `TAU_BASE_URL`           | `https://api.deepseek.com`           |
| `TAU_SYSTEM_PROMPT_FILE` | built-in prompt                      |

## Behaviour

- Assistant replies are rendered as Markdown: headings, emphasis, inline and
  fenced code, lists, quotes, rules and tables. User prompts and tool output
  stay literal.
- `internal/agent` runs one step at a time: stream a generation, then run each
  tool call. It stops at 200 steps.
- Tool output is capped at 64 KiB, keeping the head and tail. Tool calls time
  out after 120 s, and a stream that goes silent for 90 s fails the run.
- Incoming model streams are capped at 1 MiB per SSE line (including line
  endings), 4 MiB per event data payload, and 8 MiB of arguments per tool call.
  Each stream allows at most 128 tool calls and 32 MiB of total arguments.
  Exceeding a limit fails the stream without executing its buffered calls.
- There are no approval prompts or path confinement: the container is the
  boundary. Context-length errors are surfaced, not compacted around.

## DeepSeek peak pricing

For DeepSeek models, the footer shows the window end in Swiss time, e.g.
`peak · off-peak at 05:00` (or `11:00`; `06:00` and `12:00` in summer), in Rose
Pine Love only during peak pricing. Peak windows are Monday–Friday **UTC**,
01:00–04:00 and 06:00–10:00 (end exclusive), excluding Chinese public holidays
by the **Beijing (UTC+8) date**. Make-up working weekends remain off-peak. The
indicator updates while idle as well as during a run.

Holiday schedules come from
[holiday-cn](https://github.com/NateScarlet/holiday-cn), which tracks State
Council notices. The TUI refreshes the calendar in the background at startup and
daily, with a five-second timeout. The published 2026 calendar is embedded for
offline use; if another year's calendar is unavailable or still unpublished, the
indicator stays hidden rather than guessing.

## Sessions

Every run writes its transcript to `$XDG_STATE_HOME/tau/sessions/` (by default
`~/.local/state/tau/sessions/`) as one file per process,
`YYYYMMDDTHHMMSS.mmm-<pid>.jsonl`. Each line is one message:

```json
{"role":"user","text":"fix the tests"}
{"role":"assistant","calls":[{"id":"call_1","name":"read","args":{"path":"x.go"}}]}
{"role":"tool","results":[{"call_id":"call_1","content":"package x\n...","is_error":false}]}
{"role":"assistant","text":"done"}
```

Files are write-only: tau neither resumes nor reads them back, and a failure to
create one is not fatal. Like debug logs, they are never pruned.
