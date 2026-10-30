package tui

// A content snapshot is a block's version: it also catches replacements with
// equal-length text and changes to a tool's failure marker. Strings are not
// copied, and unchanged snapshots compare without scanning the text.
type blockRenderKey struct {
	width  int
	kind   blockKind
	text   string
	name   string
	failed bool
	// meta and preview are the result rows under a call, and more is the count
	// the preview left out, so a call that gains a result re-renders.
	meta    string
	preview string
	more    int
	// plain marks a reply that is still streaming. Its literal text stands in
	// for Markdown until the generation ends, so the key changes — and the
	// block re-renders — when the run settles.
	plain bool
}

type blockCache struct {
	key   blockRenderKey
	lines []string
}

func (b *block) renderKey(width int, plain bool) blockRenderKey {
	return blockRenderKey{
		width: width, kind: b.kind, text: b.text, name: b.name, failed: b.failed,
		meta: b.meta, preview: b.preview, more: b.more, plain: plain,
	}
}

// cachedLines returns b's styled lines at width, re-rendering only when its
// content or width changed. plain renders the block as literal wrapped text
// instead of Markdown.
func (b *block) cachedLines(width int, plain bool) []string {
	key := b.renderKey(width, plain)
	if b.rendered.key != key {
		b.rendered = blockCache{key: key, lines: b.lines(width, plain)}
	}

	return b.rendered.lines
}

// transcriptCache is the transcript joined into the viewport's lines. Each
// block caches its own rendered lines, so a rebuild only re-joins them; the
// transcript's mutations set dirty, and width catches a resize.
type transcriptCache struct {
	lines []string
	width int
	dirty bool
}

// lines returns the transcript's viewport lines and whether it had to rebuild
// them. streaming marks the reply that is still being generated, which renders
// as literal text until the run ends.
func (t *transcript) lines(width int, streaming bool) ([]string, bool) {
	if !t.cache.dirty && t.cache.width == width {
		return t.cache.lines, false
	}

	var lines []string
	for i := range t.blocks {
		for range t.gap(i) {
			lines = append(lines, "")
		}
		lines = append(lines, t.blocks[i].cachedLines(width, t.plain(i, streaming))...)
	}
	t.cache = transcriptCache{lines: lines, width: width}

	return lines, true
}

// plain reports whether block i is the reply that is still streaming. Only the
// newest block can be live, and only a reply renders literally: the rest are
// settled and keep their Markdown.
func (t *transcript) plain(i int, streaming bool) bool {
	return streaming && i == len(t.blocks)-1 && t.blocks[i].kind == blockAssistantText
}

// gap is the number of blank rows before block i. A run of tool calls stays
// tight so a burst of tools reads as one group, and every other boundary gets
// a single blank row.
func (t *transcript) gap(i int) int {
	if i == 0 {
		return 0
	}

	prev, next := t.blocks[i-1].kind, t.blocks[i].kind
	if prev == blockToolCall && next == blockToolCall {
		return 0
	}

	return 1
}
