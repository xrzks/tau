package tui

// A content snapshot is a block's version: it also catches replacements with
// equal-length text and changes to a tool's failure marker.
type blockRenderKey struct {
	width  int
	kind   blockKind
	text   string
	name   string
	failed bool
	// hasOutput says the call carries something ctrl+o can show, so a call that
	// gains a result re-renders its hint.
	hasOutput bool
	// plain marks a reply that is still streaming.
	plain bool
}

type blockCache struct {
	key   blockRenderKey
	lines []string
}

func (b *block) renderKey(width int, plain bool) blockRenderKey {
	return blockRenderKey{
		width: width, kind: b.kind, text: b.text, name: b.name, failed: b.failed,
		hasOutput: b.output != "", plain: plain,
	}
}

// cachedLines returns b's styled lines at width, re-rendering only when its
// content or width changed.
func (b *block) cachedLines(width int, plain bool) []string {
	key := b.renderKey(width, plain)
	if b.rendered.key != key {
		b.rendered = blockCache{key: key, lines: b.lines(width, plain)}
	}

	return b.rendered.lines
}

// transcriptCache is the transcript joined into the viewport's lines.
type transcriptCache struct {
	lines []string
	width int
	dirty bool
}

// lines returns the transcript's viewport lines and whether it had to rebuild
// them.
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

// plain reports whether block i is the reply that is still streaming.
func (t *transcript) plain(i int, streaming bool) bool {
	return streaming && i == len(t.blocks)-1 && t.blocks[i].kind == blockAssistantText
}

// gap is the number of blank rows before block i.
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
