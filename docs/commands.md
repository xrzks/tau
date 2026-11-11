# Commands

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
| `/resume [id]`         | opens a picker of this directory's sessions, or switches to `id`     |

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
prompt included, rather than offering a weaker guarantee. `bwrap` is a Linux
tool, and macOS refuses to nest one Seatbelt profile inside another, so under
[tau's own sandbox](sandbox.md) on macOS `/ro` is refused.

Anything else beginning with a slash is sent to the model as ordinary text, so a
path or a shell line is still a prompt.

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
