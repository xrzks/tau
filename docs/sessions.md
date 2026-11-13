# Sessions

Every run that reaches a message writes its transcript to
`$XDG_STATE_HOME/tau/sessions/` (by default `~/.local/state/tau/sessions/`) as
one file per session, `YYYYMMDDTHHMMSS.mmm-<pid>.jsonl`, named by the process
that created it. A run that never sends a message is not persisted and leaves
no file; a resumed session appends to the file it adopted. One record per line.
The first line is a `meta` record with the run's fixed inputs — effort and argv,
plus `base_url`, `no_cwd` or `no_sandbox` when one applies — and with the context that names the session (`v`, `sid`,
`model`, `cwd`, `ts`). Every later line is a bare message or event, because none
of that changes between records:

```json
{"v":2,"seq":1,"ts":"2026-10-28T12:00:00.123Z","sid":"20261028T120000.123-4821","model":"deepseek-flash","cwd":"/work","type":"meta","effort":"high","argv":["tau"]}
{"seq":2,"role":"user","text":"what does x.go export?"}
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

`type` marks the records that are not messages: `meta`, `new` and `config`.
`role` marks the rest, so `jq 'select(.role)'` yields just the conversation. A
`type: "new"` record is the `/new` boundary: the file keeps the earlier context,
but a replay starts again there. A `type: "config"` record carries a change to
`effort` (ctrl+t at the prompt), and the record written when a process continues
a session also carries the new `base_url` and `resumed: true` (the header
already names the model and working directory).

The session's id, the file stem, also names its scratch directory,
`$XDG_STATE_HOME/tau/scratch/<id>/`, so a continued session writes where it
wrote before.

An interrupted call is recorded with `err: true` and `intr: true`, so it stays
distinguishable from a tool that failed. If the process died before
writing a result at all, resume closes the call with an interrupted result and
appends that repair before continuing.

Continuing appends to the existing file: the original `meta` line stays first,
the `sid` stays the same, and `seq` continues. `-c` / `--continue` picks the
newest session recorded in the current directory (the launch directory, also
under `--no-cwd`), and works both at the prompt and for a one-shot answer. The
prompt prints that session's last question and answer before it opens, so a
follow-up has its context on screen. The session's last reasoning effort is
restored; `model` and `base_url` come from the new invocation.

Transcripts written by an older tau still read, including the version 1 records
that repeated the context on every line, with one exception: tau no longer
compacts, so a transcript that an older tau compacted (`compact` or `prune`
records) cannot be replayed exactly, and `-c` says so rather than guessing.

A transcript has one writer at a time. Both fresh and resumed sessions hold an
exclusive file lock until they close; trying to resume an active session fails
with `session is already in use`, including when it is the current session in
the same process. Continuing acquires the lock before reading or repairing the file.
The operating system releases the lock if the owning process exits or crashes.

A transcript keeps no image data. The read's result text names the picture, its
dimensions and its source, and a resume carries that text without the pixels,
so a path whose contents changed since is never silently replayed.

A failure to create a fresh transcript or append during a run is not fatal.
Opening or preparing a continued transcript must succeed before the session is
adopted. Transcripts are never pruned; scratch directories are (see the
[README](../README.md#scratch)).
