# Project instructions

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
