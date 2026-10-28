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
Build the local image first with `./taububble --build`; the image holds only the
toolchain and tools, so it needs rebuilding only when the Containerfile or the
Go version changes. The launcher records that build in `.taububble/image-built`
and trusts it on later launches instead of asking Podman, which would cost a
second engine round trip before every run; if the image goes away behind its
back (`podman rmi`, a reset Podman machine), Podman reports the missing image
and `--build` restores it. `TAUBUBBLE_DRYRUN=1 ./taububble` prints the planned command
without building anything or contacting Podman.

tau itself is compiled on the host (linux, host architecture, `CGO_ENABLED=0`)
into `.taububble/tau-linux` and mounted read-only as the container's entrypoint,
so editing the Go sources costs a recompile — the launcher rebuilds when the
binary is missing or older than a source file — and never a `--build`. This
needs Go on the host; `TAUBUBBLE_GOARCH` overrides the architecture.

The launcher uses a read-only root filesystem, drops all capabilities, and
sets `no-new-privileges`. The launch directory and tau state directory are
writable; `/tmp` and `$HOME` are ephemeral. Go caches use persistent named
volumes. No ports or container-engine socket are exposed by default.

Git metadata is resolved on the host before mounts are constructed and is
mounted **read-only**: the repository's `.git`, and for a linked worktree or a
nested launch the common directory or ancestor metadata that discovery needs.
Ordinary checkouts, linked worktrees, and launches from nested directories all
keep their index, objects, refs, hooks, and config readable, so `status`, `log`,
`diff`, `ls-files`, and the file picker work. A nested launch exposes the
ancestor's Git metadata, **not** its other working files.

The mount is the protection rather than a list of protected paths: hooks,
`core.pager` and `core.fsmonitor` in config, `core.hooksPath`, and config
`include.path` targets cannot be modified, renamed, or created from inside,
because bind mounts cannot be written. **Staging and committing happen on the
host**; `git add` fails at the read-only index. Existing `.env` and `.env.*`
files directly in the launch directory are masked as empty read-only files,
except `.example`, `.sample`, and `.template` suffixes; nested and newly created
files are not masked. `TAUBUBBLE_ARGS` supplies raw Podman options and can
weaken the boundary.

### Launcher tests

The default suite checks exact dry-run arguments using isolated Git fixtures;
it requires Bash and Git but never invokes Podman or compiles anything:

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
image; it builds the mounted tau binary if it is missing. It checks ordinary and linked checkouts at root and nested launch
paths: Git metadata cannot be modified, removed, or added to, staging is
refused, the read path still works, expected writable paths work, environment
files are masked, and unrelated host files remain invisible. Without the opt-in
variable it is skipped; when explicitly enabled, missing Podman or a missing
image is a failure.

## Commands

A prompt that starts with `/` is a command, and is not sent to the model.
Commands are TUI-only; headless mode takes the prompt literally. Typing `/`
opens a completion menu above the prompt: tab accepts the highlighted name, the
arrow keys move the highlight, and enter completes a partial name before running
it.

| Command                | Effect                                                               |
| ---------------------- | -------------------------------------------------------------------- |
| `/new`                 | starts a new context: forgets the conversation and clears the screen |
| `/ro`                  | toggles read-only mode: sandboxed `bash`, no `write` or `edit`       |
| `/skill`               | lists the skills under `~/.agents/skills/`                           |
| `/skill <name> [task]` | runs a skill: its `SKILL.md` is sent as the turn                     |

`/skill` completes skill names after the space, exactly as `/` completes command
names. A task after the name is appended to the skill's instructions, so
`/skill review the last commit` runs the review skill against that commit.

`/ro` takes `on` and `off` for an explicit setting. The mode is a session
property: `/new` keeps it, a restart clears it, and the status line shows
`read-only` while it is on. Read-only is enforced, not asked for: `write` and
`edit` are withheld and refused, and every `bash` call is spawned inside
`bwrap --ro-bind / / --dev /dev --die-with-parent`, so the working tree cannot be
written from inside it (including `/tmp`, which means commands that need scratch
space fail). The sandbox needs `bwrap` on `PATH`; without it `/ro` is refused
rather than offering a weaker guarantee. The taububble image installs it.

Anything else beginning with a slash is sent to the model as ordinary text, so a
path or a shell line is still a prompt.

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

- Assistant replies are rendered as Markdown with glamour: headings,
  emphasis, inline and fenced code, lists, quotes, rules, tables, links and
  images, with HTML reduced to its text. User prompts and tool output stay
  literal.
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
01:00–04:00 and 06:00–10:00 (end exclusive). Chinese public holidays are not
accounted for, so the indicator still shows peak on a holiday.

## Sessions

Every run writes its transcript to `$XDG_STATE_HOME/tau/sessions/` (by default
`~/.local/state/tau/sessions/`) as one file per process,
`YYYYMMDDTHHMMSS.mmm-<pid>.jsonl`. One message per line. The first line is a
`meta` record with the run's fixed inputs; every line, that one included,
starts with the same envelope:

```json
{"v":1,"seq":1,"ts":"2026-10-28T12:00:00.123Z","sid":"20261028T120000.123-4821","model":"deepseek-flash","cwd":"/work","type":"meta","effort":"high","argv":["tau"],"read_only":false}
{"v":1,"seq":2,"ts":"2026-10-28T12:00:01.004Z","sid":"20261028T120000.123-4821","model":"deepseek-flash","cwd":"/work","role":"user","text":"fix the tests"}
{"v":1,"seq":3,"ts":"2026-10-28T12:00:02.510Z","sid":"20261028T120000.123-4821","model":"deepseek-flash","cwd":"/work","role":"assistant","calls":[{"id":"call_1","name":"read","args":{"path":"x.go"}}],"usage":{"in":1200,"out":34,"cache_read":900}}
{"v":1,"seq":4,"ts":"2026-10-28T12:00:02.530Z","sid":"20261028T120000.123-4821","model":"deepseek-flash","cwd":"/work","role":"tool","results":[{"call_id":"call_1","content":"package x\n..."}]}
{"v":1,"seq":5,"ts":"2026-10-28T12:00:03.900Z","sid":"20261028T120000.123-4821","model":"deepseek-flash","cwd":"/work","role":"assistant","text":"done","usage":{"in":1400,"out":20,"cache_read":1100}}
```

The envelope (`v`, `seq`, `ts`, `sid`, `model`, `cwd`) repeats on every line so
a single line is self-describing: `tail -1`, or lines concatenated from several
files, can still be attributed and grouped. `seq` counts every record in the
file, so a gap means lines were lost; `ts` is RFC 3339 UTC with milliseconds and
sorts as a string. `usage` sits on the assistant record it paid for and counts
the whole prompt, so sum it, never diff it. Tool results join to their call by
`results[].call_id`.

```sh
# tokens and spend per session, from any mix of files
jq -s 'group_by(.sid)[] | {(.[0].sid): {in: (map(.usage.in // 0)|add), out: (map(.usage.out // 0)|add)}}' *.jsonl
# every shell command the model ran
jq -r 'select(.role=="assistant") | .calls[]? | select(.name=="bash") | .args.command' *.jsonl
# failed tool calls
jq -r 'select(.role=="tool" and .results[0].is_error) | .results[0].content' *.jsonl
```

`type` marks the meta line and `role` marks the rest, so `jq 'select(.role)'`
yields just the conversation. `read_only` is the posture at startup; `/ro` can
change it later.

Files are write-only: tau neither resumes nor reads them back, and a failure to
create one is not fatal. Like debug logs, they are never pruned.
