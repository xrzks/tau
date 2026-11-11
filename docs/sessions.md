# Sessions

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

`type` marks the records that are not messages: `meta`, `new`, `config`,
`compact` and `prune`. `role` marks the rest, so `jq 'select(.role)'` yields just the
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

A pruning, compaction's first tier, writes a `type: "prune"` record whose
`stubs` list each dropped result's `call` id and the `out` note that replaced
it. A resume swaps those results for the notes in the active context and keeps
the originals in the redrawn scrollback; a stub whose call has no result in the
active context fails the load.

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
from the new invocation. In the TUI, `/resume` opens a full-screen picker of the other
sessions recorded in the current directory, the most recently active first.
Each entry shows the prompt that opened its context, how long ago it was last
active, how many prompts the context holds and its id. `j` and `k` (or the
arrows) move, `g` and `G` jump to the ends, enter switches to the highlighted
session and esc goes back to the conversation. `/` starts a search that filters
the list by prompt or id (every word must match, case aside); enter ends it and
keeps the filter, so `j` and `k` move through what it matched, and esc drops it.
Esc on a filtered list clears the filter before it closes the picker. `/resume <id>` switches in one step, with the same
unique-prefix matching as `--resume`. The picker reads the list each time it
opens, so it shows sessions written since, but not while you search it. The
session this process is appending to is locked by it and so is left out.
Switching closes the transcript this process was appending to and redraws
the conversation from the chosen one, so the next turn continues it. A failed
switch leaves the current conversation and its runtime configuration unchanged.
A transcript whose records predate the
session header, or whose compactions predate the summary, cannot be replayed and
is left out of the picker. A transcript written by an earlier tau still reads: the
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
