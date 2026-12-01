# Edits

tau changes files directly: `edit` replaces one exact snippet, `write` sets a
whole file, and `bash` does the rest — `gofmt -w`, `sed -i`, a codemod, `mv`,
`rm`, a build that regenerates files. Anything under the launch directory is
writable except `.git` directories and `.env*` files, at any depth: git stays
your way back, and tau cannot commit.

Before and after every turn tau snapshots the launch directory into a git
repository of its own (in its state directory, never your `.git`), and the files
that differ are the turn's changes. Gitignored files are not snapshotted, so a
rebuilt `dist/` or `node_modules/` is not listed, and neither are `.env*` files
or git repositories nested in the directory: tau says once which nested
repositories it leaves out, and edits inside them are yours to undo with their
own git. Nothing opens when the turn ends: the line above the prompt counts the
changes (`** 2 changed files · /changes to keep or revert`). `/changes` opens a
panel over the whole screen that lists the files with the selected one's diff
under it; the mouse wheel scrolls the diff. Only what you decide goes into the
conversation; the diffs do not.

| Key              | Effect                                              |
| ---------------- | --------------------------------------------------- |
| `↑`/`↓`, `k`/`j` | select a file                                       |
| `pgdn`/`pgup`    | scroll its diff (also `space`, `ctrl+d`/`ctrl+u`)   |
| `y`              | keep this file                                      |
| `n`              | revert it to before the turn that first changed it  |
| `r`              | send it back to the model with an optional note     |
| `a`              | keep every file left                                |
| `esc`, `q`       | close; the rest wait for the next `/changes`        |
| `ctrl+c`         | close and interrupt the run                         |

A file tau changed over several turns reverts to how it was before the first,
or, if you edited it between them, to how you left it.
A revert refuses a file you edited after tau's turn, so your own change is not
lost; a file you edit while a turn runs counts as tau's. It also refuses a file
that was gitignored before the turn, of which tau has no copy, and a file that
is now a directory with files in it. The model hears what
you decided with your next question, or, when you sent a file back, as soon as
the panel closes, and revises it then.

The snapshots belong to the session and are deleted when it ends, so `-c` starts
with nothing to review. A launch directory with more than 20 000 files, or one
that holds `$HOME`, is not snapshotted: tau says so, and with `$HOME` keeps the
directory read-only altogether. `-ro`/`--read-only` turns editing off, and so
does `--no-cwd`.

## Scratch

Each session has its own scratch directory,
`~/.local/state/tau/scratch/<session-id>/`, for files that do not belong in your
tree: the model can try code, download and convert files, or draw a plot there,
and point you at the absolute path of anything worth keeping. In a read-only
session `bash` runs there. Scratch directories outlive their session; one
untouched for 30 days, or left empty for an hour, is removed the next time tau
starts, unless its session is still running.
