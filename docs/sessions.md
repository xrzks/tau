# Sessions

Every run that reaches a message writes its transcript to
`$XDG_STATE_HOME/tau/sessions/` (by default `~/.local/state/tau/sessions/`) as
one file per conversation, `YYYYMMDDTHHMMSS.mmm-<pid>.jsonl`. A run that never
sends a message leaves no file. The first line is a header naming the layout
version, the model and the working directory; every later line is one message,
exactly as the model saw it:

```json
{"v":4,"model":"deepseek-flash","cwd":"/work"}
{"role":"user","text":"what does x.go export?"}
{"role":"assistant","calls":[{"id":"call_1","name":"read","args":{"path":"x.go"}}],"usage":{"in":1200,"out":34,"cache_read":900}}
{"role":"tool","results":[{"call_id":"call_1","content":"package x\n..."}]}
{"role":"assistant","text":"done","usage":{"in":1400,"out":20,"cache_read":1100}}
```

`usage` sits on the assistant message it paid for and counts the whole prompt,
so sum it, never diff it. One file holds one conversation: `/new` starts
another file, and the one it leaves keeps what was said in it, for `/resume`
to find. A transcript an earlier tau wrote may hold a `{"type":"new"}` line,
the boundary `/new` used to leave inside the file; it is still read as one, and
continuing starts again there. A `/compact` leaves a boundary that carries the
summary, the focus it was given and what it cost, and continuing starts from
the summary:

```json
{"type":"compact","focus":"the parser","text":"Goal: ...","usage":{"in":48000,"out":900}}
```

A tool result is written as the model saw it, already capped at 64 KiB (see
[configuration](configuration.md#behaviour)), with a
`[tau: transcript keeps N of M bytes]` marker in the rare case tau's own notes
take it past that. A transcript keeps no image data; the read's result text
names the picture, so a continued session carries that text without the
pixels.

A continued session does not read every result whole. The newest results are
kept as they were while together they fit in 256 KiB, four results at the
cap, which covers the files and commands the last few questions worked with;
the first one that does not fit, and every one before it, is cut to a 1 KiB
head and tail with a `[tau: transcript keeps 1024 of N bytes]` marker. When
anything was cut, the system prompt tells the model that older tool results
were shortened and that it should re-read the file or rerun the command
rather than rely on one. The context the model sees during a run is never
clipped.

```sh
# tokens per session, compactions included
jq -s '{in: (map(.usage.in // 0)|add), out: (map(.usage.out // 0)|add)}' file.jsonl
# the summaries /compact wrote
jq -r 'select(.type=="compact") | .text' file.jsonl
# every shell command the model ran
jq -r 'select(.role=="assistant") | .calls[]? | select(.name=="bash") | .args.command' *.jsonl
# failed tool calls
jq -r 'select(.role=="tool") | .results[] | select(.is_error) | .call_id + ": " + .content' *.jsonl
```

`-c` / `--continue` picks the newest transcript recorded in the current
directory (the launch directory, also under `--no-cwd`) and appends to it; it
works both at the prompt and for a one-shot answer. The prompt prints that
session's last question and answer before it opens, so a follow-up has its
context on screen. Model and reasoning effort come from the new invocation. A
session still open in another tau is not continued: the two would write one
transcript and share one set of snapshots, so tau says so and exits with
status 2. A running session holds a lock, `snapshots/<id>.lock` in the state
directory, which also keeps another tau from pruning its snapshots and scratch.
Transcripts written by another version of tau are skipped, except those of
layout version 3, which clipped every tool result to 1 KiB as it wrote it: they
are continued as written, and the model is told their results are shortened.
A continued transcript keeps the header it started with. A line that does not
parse, such as one cut short by a crash, is skipped, and a call that never got a
result is closed with an interrupted one.

`-r` / `--resume`, or `/resume` at the prompt, lists the other sessions
recorded in the current directory, most recently used first; typing filters
them and `enter` switches to the chosen one. Each is named by its first
question, which a `/compact` does not change. A compacted conversation is
printed from the boundary on, with the summary as its first answer. `/new` at
the prompt closes the session it runs in and starts one of its own, with its own
transcript, lock and scratch directory, so the old one is offered here.

The session's id, the file stem, also names its scratch directory,
`$XDG_STATE_HOME/tau/scratch/<id>/`, so a continued session writes where it
wrote before.

A failure to write the transcript is not fatal: tau says so once and carries on
without it. Transcripts are never pruned; scratch directories are (see the
[README](../README.md#scratch)).
