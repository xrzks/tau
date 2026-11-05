# Compaction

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
