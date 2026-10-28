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
}

type blockCache struct {
	key   blockRenderKey
	lines []string
}

func (b *block) renderKey(width int) blockRenderKey {
	return blockRenderKey{width: width, kind: b.kind, text: b.text, name: b.name, failed: b.failed}
}

func (b *block) cachedLines(width int) []string {
	key := b.renderKey(width)
	if b.rendered.key != key {
		b.rendered = blockCache{key: key, lines: b.lines(width)}
	}
	return b.rendered.lines
}

// transcriptCache is the transcript joined into the viewport's lines. Each
// block caches its own rendered lines, so a rebuild only re-joins them; the
// cache exists so an unchanged transcript is neither re-joined nor reallocated
// on every frame. count is the number of blocks the lines were joined from,
// which catches blocks dropped without a replacement.
type transcriptCache struct {
	lines []string
	count int
}

// renderLines returns the transcript and whether it had to rebuild it.
func (m *model) renderLines() ([]string, bool) {
	width := max(1, m.width)
	if len(m.blocks) == m.transcript.count && !m.staleKeys(width) {
		return m.transcript.lines, false
	}

	var lines []string
	for i := range m.blocks {
		for range m.blockGap(i) {
			lines = append(lines, "")
		}
		lines = append(lines, m.blocks[i].cachedLines(width)...)
	}
	m.transcript = transcriptCache{lines: lines, count: len(m.blocks)}

	return lines, true
}

// staleKeys reports whether any block's cached lines no longer match its
// content. A block appended since the last join has no key yet, so an eviction
// that shifts the survivors is caught by the new block at the end.
func (m *model) staleKeys(width int) bool {
	for i := range m.blocks {
		if m.blocks[i].rendered.key != m.blocks[i].renderKey(width) {
			return true
		}
	}

	return false
}
