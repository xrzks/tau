package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	cmd "github.com/xrzks/tau/internal/command"
	"github.com/xrzks/tau/internal/openai"
)

// Assemble the reference transcript without consulting either cache.
func uncachedTranscript(m *model) []string {
	var lines []string
	for i, b := range m.transcript.blocks {
		for range m.transcript.gap(i) {
			lines = append(lines, "")
		}
		lines = append(lines, b.lines(max(1, m.width), m.transcript.plain(i, m.streaming()))...)
	}
	return lines
}

// renderTranscript checks the cached transcript against the reference and
// reports whether the cache had to rebuild it.
func renderTranscript(t *testing.T, m *model) ([]string, bool) {
	t.Helper()
	want := uncachedTranscript(m)
	got, changed := m.renderLines()
	if !slices.Equal(got, want) {
		t.Fatalf("cached transcript = %q, want uncached %q", got, want)
	}
	return got, changed
}

// assertCachedTranscript renders without caring whether the cache rebuilt.
func assertCachedTranscript(t *testing.T, m *model) []string {
	t.Helper()
	got, _ := renderTranscript(t, m)
	return got
}

func TestRenderCacheNoOpPreservesTranscript(t *testing.T) {
	m := model{width: 40, transcript: transcript{blocks: []block{{kind: blockNotice, text: "unchanged"}}}}
	before := assertCachedTranscript(t, &m)
	for range 3 {
		got, changed := renderTranscript(t, &m)
		if changed {
			t.Fatal("no-op render rebuilt the transcript")
		}
		if &got[0] != &before[0] || len(got) != len(before) || cap(got) != cap(before) {
			t.Fatal("no-op render did not preserve transcript slice")
		}
	}
}

func TestRenderCacheInvalidation(t *testing.T) {
	t.Run("width", func(t *testing.T) {
		m := model{width: 40, transcript: transcript{blocks: []block{{kind: blockToolCall, name: "read", text: "alpha beta gamma"}}}}
		before := assertCachedTranscript(t, &m)
		m.width = 12
		got, changed := renderTranscript(t, &m)
		if !changed || slices.Equal(got, before) {
			t.Fatal("width change did not rebuild the transcript")
		}
	})

	t.Run("appended text", func(t *testing.T) {
		m := model{width: 40, transcript: transcript{blocks: []block{{kind: blockAssistantText, text: "alpha"}}}}
		before := assertCachedTranscript(t, &m)
		m.transcript.appendText(" beta")
		got, changed := renderTranscript(t, &m)
		if !changed || slices.Equal(got, before) {
			t.Fatal("appended text did not rebuild the transcript")
		}
		if plain := ansi.Strip(strings.Join(got, "\n")); plain != "alpha beta" {
			t.Fatalf("output = %q, want the appended text", plain)
		}
	})
}

func TestRenderCacheEmptyToolErrorInvalidatesMarker(t *testing.T) {
	m := model{width: 40}
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{
		Part:    openai.CallPart{Name: "bash", Args: []byte(`{"command":"false"}`)},
		Summary: "false",
		Started: true,
	}})
	before := assertCachedTranscript(t, &m)
	text := m.transcript.blocks[0].text
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{IsError: true}})
	got, changed := renderTranscript(t, &m)
	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].text != text || !m.transcript.blocks[0].failed {
		t.Fatalf("empty error should change only the failure marker: blocks = %+v", m.transcript.blocks)
	}
	if !changed || slices.Equal(before, got) {
		t.Fatal("empty error did not invalidate the transcript")
	}
	want := failedMark + "bash false\n    … ctrl+o for the full output"
	if plain := ansi.Strip(strings.Join(got, "\n")); plain != want {
		t.Fatalf("failed output = %q, want %q", plain, want)
	}
}

func TestRenderCacheMatchesUncachedOutput(t *testing.T) {
	for _, width := range []int{0, 1, 12, 40, 80} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			m := model{width: width, transcript: transcript{blocks: []block{
				{kind: blockUserText, text: "first line\n\nsecond line\n"},
				{kind: blockAssistantText, text: "# Heading\n\n**bold** and `code`\n\n- a list item"},
				{kind: blockToolCall, name: "read", text: "some/long/path.go"},
				{kind: blockToolCall, name: "bash", text: "false\nfailure output", failed: true},
				{kind: blockNotice, text: "a notice that may wrap"},
				{kind: blockAssistantText, text: ""},
			}}}
			assertCachedTranscript(t, &m)
			assertCachedTranscript(t, &m)
		})
	}
}

func TestRenderCacheResetClearsOldOutput(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.width = 40
	m.transcript.add(block{kind: blockNotice, text: "old transcript"})
	assertCachedTranscript(t, m)
	m.runCommand(cmd.Command{Name: "new"})
	got, changed := renderTranscript(t, m)
	if len(got) != 0 {
		t.Fatalf("reset output = %q, want no old lines", got)
	}
	if !changed {
		t.Fatal("reset did not invalidate the transcript")
	}
	if _, changed := renderTranscript(t, m); changed {
		t.Fatal("no-op render after reset rebuilt the transcript")
	}
	m.transcript.add(block{kind: blockNotice, text: "new transcript"})
	got = assertCachedTranscript(t, m)
	if plain := ansi.Strip(strings.Join(got, "\n")); plain != "! new transcript" {
		t.Fatalf("output after reset = %q", plain)
	}
}

func TestCachedViewportHeightChangeClampsOffset(t *testing.T) {
	m := scrollModel(t, 20)
	m.layout()
	press(m, pgUp())
	if m.vp.YOffset() == 0 {
		t.Fatal("expected a nonzero offset before growing the viewport")
	}
	resize(m, 100)
	if _, changed := m.renderLines(); changed {
		t.Fatal("height-only resize invalidated the transcript")
	}
	m.layout()
	if !m.vp.AtTop() || !m.vp.AtBottom() {
		t.Fatalf("offset = %d, want a clamp to zero when all content fits", m.vp.YOffset())
	}
}

func TestRenderCacheEvictionPreservesOutput(t *testing.T) {
	m := model{width: 40}
	for i := 0; i < maxBlocks; i++ {
		m.transcript.add(block{kind: blockToolCall, name: "read", text: fmt.Sprintf("file-%03d.go", i)})
	}
	assertCachedTranscript(t, &m)
	// The block count stays constant, so the eviction has to invalidate the
	// transcript on its own.
	m.transcript.add(block{kind: blockNotice, text: "replacement"})
	got, changed := renderTranscript(t, &m)
	if len(m.transcript.blocks) != maxBlocks || m.transcript.blocks[0].text != "file-001.go" {
		t.Fatalf("eviction retained the wrong blocks: count=%d first=%q", len(m.transcript.blocks), m.transcript.blocks[0].text)
	}
	if !changed {
		t.Fatal("eviction did not invalidate the transcript")
	}
	if strings.Contains(strings.Join(got, "\n"), "file-000.go") {
		t.Fatal("evicted block remains in rendered output")
	}
	// Evict again with caches populated, including the new notice and its gap.
	m.transcript.add(block{kind: blockToolCall, name: "read", text: "last.go"})
	assertCachedTranscript(t, &m)
}

func TestRenderCacheReusesUnchangedBlocks(t *testing.T) {
	m := model{width: 40, transcript: transcript{blocks: []block{
		{kind: blockUserText, text: "question"},
		{kind: blockAssistantText, text: "**Earlier** answer"},
		{kind: blockToolCall, name: "read", text: "file.go"},
		{kind: blockAssistantText, text: "streaming"},
	}}}
	assertCachedTranscript(t, &m)
	before := make([][]string, len(m.transcript.blocks))
	for i := range m.transcript.blocks {
		before[i] = m.transcript.blocks[i].rendered.lines
		if len(before[i]) == 0 {
			t.Fatalf("block %d has no rendered lines", i)
		}
	}
	m.transcript.appendText(" more text")
	if _, changed := renderTranscript(t, &m); !changed {
		t.Fatal("changed block did not invalidate the transcript")
	}
	for i := 0; i < 3; i++ {
		if &before[i][0] != &m.transcript.blocks[i].rendered.lines[0] {
			t.Errorf("unchanged block %d did not reuse its rendered slice", i)
		}
	}
	if &before[3][0] == &m.transcript.blocks[3].rendered.lines[0] {
		t.Error("changed block reused stale rendered slice")
	}
}

func TestRenderCacheKeyInvalidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*model)
	}{
		{"width", func(m *model) { m.width = 12 }},
		{"equal-length text", func(m *model) { m.transcript.blocks[0].text = "omega beta gamma" }},
		{"name", func(m *model) { m.transcript.blocks[0].name = "grep" }},
		{"kind", func(m *model) { m.transcript.blocks[0].kind = blockNotice }},
		{"failure marker", func(m *model) { m.transcript.blocks[0].failed = true }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := model{width: 40, transcript: transcript{blocks: []block{{kind: blockToolCall, name: "read", text: "alpha beta gamma"}}}}
			before := assertCachedTranscript(t, &m)
			cached := m.transcript.blocks[0].rendered
			tt.change(&m)
			m.transcript.invalidate()
			got, changed := renderTranscript(t, &m)
			if m.transcript.blocks[0].rendered.key == cached.key {
				t.Fatal("mutation did not invalidate block key")
			}
			if &m.transcript.blocks[0].rendered.lines[0] == &cached.lines[0] {
				t.Fatal("mutation reused stale block slice")
			}
			if !changed || slices.Equal(got, before) {
				t.Fatal("mutation did not change rendered output")
			}
		})
	}
}

func TestStreamedReplyRendersLiterallyUntilDone(t *testing.T) {
	const text = "## Heading\n\n**bold** and `code`"
	m := model{width: 40, run: runner{phase: runStreaming}, transcript: transcript{blocks: []block{{kind: blockAssistantText, text: text}}}}

	got, _ := m.renderLines()
	if plain := ansi.Strip(strings.Join(got, "\n")); plain != text {
		t.Fatalf("streaming output = %q, want the literal text", plain)
	}

	m.run.phase = runIdle
	m.transcript.invalidate()
	got, changed := m.renderLines()
	if !changed {
		t.Fatal("settled reply did not rebuild the transcript")
	}
	plain := ansi.Strip(strings.Join(got, "\n"))
	if strings.Contains(plain, "##") || strings.Contains(plain, "**") || strings.Contains(plain, "`") {
		t.Fatalf("settled output = %q, want Markdown", plain)
	}
	if !strings.Contains(plain, "Heading") || !strings.Contains(plain, "bold") || !strings.Contains(plain, "code") {
		t.Fatalf("settled output = %q, want the reply content", plain)
	}
	if _, changed := m.renderLines(); changed {
		t.Fatal("settled reply was rendered twice")
	}
}

func TestOnlyTheLiveReplyIsLiteral(t *testing.T) {
	m := model{width: 40, run: runner{phase: runStreaming}, transcript: transcript{blocks: []block{
		{kind: blockAssistantText, text: "**done**"},
		{kind: blockAssistantText, text: "**live"},
	}}}

	got, _ := m.renderLines()
	plain := ansi.Strip(strings.Join(got, "\n"))
	if strings.Contains(plain, "**done**") || !strings.Contains(plain, "done") {
		t.Fatalf("settled block output = %q, want its Markdown", plain)
	}
	if !strings.Contains(plain, "**live") {
		t.Fatalf("live block output = %q, want the literal text", plain)
	}
}

func TestStreamedReplyWrapsAtWidth(t *testing.T) {
	m := model{width: 12, run: runner{phase: runStreaming}, transcript: transcript{blocks: []block{
		{kind: blockAssistantText, text: strings.Repeat("word ", 12)},
	}}}

	got, _ := m.renderLines()
	for _, line := range got {
		if w := ansi.StringWidth(ansi.Strip(line)); w > 12 {
			t.Fatalf("line %q has width %d, want at most 12", line, w)
		}
	}
}
