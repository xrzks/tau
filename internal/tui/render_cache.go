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

// Keep only the most recent width/content version, so resizing or streaming
// cannot accumulate historical copies of rendered replies.
type transcriptCache struct {
	keys    []blockRenderKey
	lines   []string
	version uint64
}

func (m *model) renderLines() []string {
	width := max(1, m.width)
	changed := len(m.transcript.keys) != len(m.blocks)
	if !changed {
		for i := range m.blocks {
			if m.transcript.keys[i] != m.blocks[i].renderKey(width) {
				changed = true
				break
			}
		}
	}
	if !changed {
		return m.transcript.lines
	}

	keys := make([]blockRenderKey, len(m.blocks))
	var lines []string
	for i := range m.blocks {
		keys[i] = m.blocks[i].renderKey(width)
		for range m.blockGap(i) {
			lines = append(lines, "")
		}
		lines = append(lines, m.blocks[i].cachedLines(width)...)
	}
	m.transcript.keys = keys
	m.transcript.lines = lines
	m.transcript.version++
	return lines
}
