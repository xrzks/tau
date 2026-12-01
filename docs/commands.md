# Commands and skills

tau reads your own commands and skills from the cross-client `.agents`
directories: `~/.agents` for your own, and `.agents` at the project root for a
project's. The project root is the nearest directory at or above the launch
directory holding a `.git` entry, or the launch directory itself outside a
repository. Under `--no-cwd` the project's are not read. Both are loaded once,
at startup.

```text
~/.agents/commands/<name>.md
~/.agents/skills/<name>/SKILL.md
<root>/.agents/commands/<name>.md
<root>/.agents/skills/<name>/SKILL.md
```

## Running one

`/name args` runs the command or skill called `name`; the rest of the line is
its arguments. The conversation shows what you typed, and the model gets what it
stands for. Typing `/` opens a menu of the built-ins, commands and skills, with
their descriptions: the names that start with what you typed, then those that
contain it. `tab` takes the highlighted name, `enter` takes it too unless the
prompt already reads as it, in which case it runs, and `esc` closes the menu.
A skill is tagged `skill` in the menu, since the model may also run it on its
own; a command is not.

When two share a name, the built-ins (`/changes`, `/compact`, `/exit`, `/new`,
`/quit`, `/resume`) win, then commands, then skills, and a project's entry wins
over your own. Each name something else hides is noted once when the prompt
comes up, such as `· /review: the command hides the skill of the same name` or
`· /review: the project's command hides your command of the same name`. The
model still sees a skill a command hides, but not your skill that a project's
skill replaces. A near miss of any name, such as `/reveiw` for `/review`, is
refused rather than sent, and stays in the prompt for you to fix; any other
slash word, such as `/etc/hosts`, is a question.

A one-shot run expands `/name` too, so piped input becomes its arguments:

```sh
git diff | tau /review
```

## Commands

A command is a prompt template. Its file name, without `.md`, is its name; a
name with a space or a slash is skipped. The optional frontmatter gives the
description the menu shows, and without one the first line of the body stands
in.

```markdown
---
description: Review a change for bugs
---

Review $ARGUMENTS for correctness bugs. Lead with the worst one.
```

Every `$ARGUMENTS` is replaced by the arguments. A template without it gets the
arguments after a blank line. The file is read again each time it runs.

## Skills

A skill is a directory holding a `SKILL.md`, the Agent Skills layout:

```markdown
---
name: release-notes
description: Write release notes from the commits since the last tag.
---

Read the git log, group the commits and write the notes.
```

`name` defaults to the directory's name. Every skill's name, description and
path are added to the system prompt, and the model reads the `SKILL.md` with
`read` when a question matches; files it names sit next to it. That costs the
prompt a few lines per skill on every request. `/name task` skips the guess:
the skill's instructions are sent as the turn, with the task after them.

A directory without a readable `SKILL.md` is skipped, only the top level of
`skills` is scanned, and a missing directory is not an error.
