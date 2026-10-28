package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/core"
)

// Assemble the reference transcript without consulting either cache.
func uncachedTranscript(m *model) []string {
	var lines []string
	for i, b := range m.blocks {
		for range m.blockGap(i) {
			lines = append(lines, "")
		}
		lines = append(lines, b.lines(max(1, m.width))...)
	}
	return lines
}

func assertCachedTranscript(t *testing.T, m *model) []string {
	t.Helper()
	want := uncachedTranscript(m)
	got := m.renderLines()
	if !slices.Equal(got, want) {
		t.Fatalf("cached transcript = %q, want uncached %q", got, want)
	}
	return got
}

func TestRenderCacheReusesUnchangedBlocks(t *testing.T) {
	m := model{width: 40, blocks: []block{
		{kind: blockUserText, text: "question"},
		{kind: blockAssistantText, text: "**Earlier** answer"},
		{kind: blockToolCall, name: "read", text: "file.go"},
		{kind: blockAssistantText, text: "streaming"},
	}}
	assertCachedTranscript(t, &m)
	before := make([][]string, len(m.blocks))
	for i := range m.blocks {
		before[i] = m.blocks[i].rendered.lines
		if len(before[i]) == 0 {
			t.Fatalf("block %d has no rendered lines", i)
		}
	}
	version := m.transcript.version
	m.blocks[3].text += " more text"
	assertCachedTranscript(t, &m)
	if m.transcript.version != version+1 {
		t.Fatalf("version = %d, want %d", m.transcript.version, version+1)
	}
	for i := 0; i < 3; i++ {
		if &before[i][0] != &m.blocks[i].rendered.lines[0] {
			t.Errorf("unchanged block %d did not reuse its rendered slice", i)
		}
	}
	if &before[3][0] == &m.blocks[3].rendered.lines[0] {
		t.Error("changed block reused stale rendered slice")
	}
}

func TestRenderCacheNoOpPreservesTranscript(t *testing.T) {
	m := model{width: 40, blocks: []block{{kind: blockNotice, text: "unchanged"}}}
	before := assertCachedTranscript(t, &m)
	version := m.transcript.version
	keys := m.transcript.keys
	for range 3 {
		got := assertCachedTranscript(t, &m)
		if m.transcript.version != version {
			t.Fatalf("no-op render changed version from %d to %d", version, m.transcript.version)
		}
		if &got[0] != &before[0] || len(got) != len(before) || cap(got) != cap(before) {
			t.Fatal("no-op render did not preserve transcript slice")
		}
		if &m.transcript.keys[0] != &keys[0] {
			t.Fatal("no-op render replaced transcript keys")
		}
	}
}

func TestRenderCacheKeyInvalidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*model)
	}{
		{"width", func(m *model) { m.width = 12 }},
		{"equal-length text", func(m *model) { m.blocks[0].text = "omega beta gamma" }},
		{"name", func(m *model) { m.blocks[0].name = "grep" }},
		{"kind", func(m *model) { m.blocks[0].kind = blockNotice }},
		{"failure marker", func(m *model) { m.blocks[0].failed = true }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := model{width: 40, blocks: []block{{kind: blockToolCall, name: "read", text: "alpha beta gamma"}}}
			before := assertCachedTranscript(t, &m)
			cached := m.blocks[0].rendered
			version := m.transcript.version
			tt.change(&m)
			got := assertCachedTranscript(t, &m)
			if m.blocks[0].rendered.key == cached.key {
				t.Fatal("mutation did not invalidate block key")
			}
			if &m.blocks[0].rendered.lines[0] == &cached.lines[0] {
				t.Fatal("mutation reused stale block slice")
			}
			if m.transcript.version != version+1 {
				t.Fatalf("version = %d, want %d", m.transcript.version, version+1)
			}
			if slices.Equal(got, before) {
				t.Fatal("mutation did not change rendered output")
			}
		})
	}
}

func TestRenderCacheEmptyToolErrorInvalidatesMarker(t *testing.T) {
	m := model{width: 40}
	m.handleEvent(agent.Event{Kind: agent.EventCallStart, Call: &core.CallPart{
		Name: "bash", Args: []byte(`{"command":"false"}`),
	}})
	before := assertCachedTranscript(t, &m)
	text := m.blocks[0].text
	version := m.transcript.version
	m.handleEvent(agent.Event{Kind: agent.EventCallEnd, IsError: true, Text: ""})
	got := assertCachedTranscript(t, &m)
	if len(m.blocks) != 1 || m.blocks[0].text != text || !m.blocks[0].failed {
		t.Fatalf("empty error should change only the failure marker: blocks = %+v", m.blocks)
	}
	if m.transcript.version != version+1 || slices.Equal(before, got) {
		t.Fatal("empty error did not invalidate the transcript")
	}
	want := failedMark + "bash false"
	if plain := ansi.Strip(strings.Join(got, "\n")); plain != want {
		t.Fatalf("failed output = %q, want %q", plain, want)
	}
}

func TestRenderCacheMatchesUncachedOutput(t *testing.T) {
	for _, width := range []int{0, 1, 12, 40, 80} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			m := model{width: width, blocks: []block{
				{kind: blockUserText, text: "first line\n\nsecond line\n"},
				{kind: blockAssistantText, text: "# Heading\n\n**bold** and `code`\n\n- a list item"},
				{kind: blockToolCall, name: "read", text: "some/long/path.go"},
				{kind: blockToolCall, name: "bash", text: "false\nfailure output", failed: true},
				{kind: blockNotice, text: "a notice that may wrap"},
				{kind: blockAssistantText, text: ""},
			}}
			assertCachedTranscript(t, &m)
			assertCachedTranscript(t, &m)
			// Changing a kind also changes spacing between adjacent tools.
			m.blocks[2].kind = blockNotice
			assertCachedTranscript(t, &m)
		})
	}
}

func TestRenderCacheResetClearsOldOutput(t *testing.T) {
	for _, reset := range []string{"blocks=nil", "/new"} {
		t.Run(reset, func(t *testing.T) {
			m := newModel(context.Background(), "test")
			m.agent = agent.New(agent.Config{})
			m.width = 40
			m.addBlock(block{kind: blockNotice, text: "old transcript"})
			assertCachedTranscript(t, m)
			version := m.transcript.version
			if reset == "/new" {
				m.runCommand(command{name: "new"})
			} else {
				m.blocks = nil
			}
			if got := assertCachedTranscript(t, m); len(got) != 0 {
				t.Fatalf("reset output = %q, want no old lines", got)
			}
			if len(m.transcript.keys) != 0 || m.transcript.version != version+1 {
				t.Fatalf("reset cache = %+v, want empty keys and version %d", m.transcript, version+1)
			}
			assertCachedTranscript(t, m)
			if m.transcript.version != version+1 {
				t.Fatal("no-op render after reset changed version")
			}
			m.addBlock(block{kind: blockNotice, text: "new transcript"})
			got := assertCachedTranscript(t, m)
			if plain := ansi.Strip(strings.Join(got, "\n")); plain != "! new transcript" {
				t.Fatalf("output after reset = %q", plain)
			}
		})
	}
}

func TestCachedViewportHeightChangeClampsOffset(t *testing.T) {
	m := scrollModel(t, 20)
	m.layout()
	press(m, pgUp())
	if m.vp.YOffset() == 0 {
		t.Fatal("expected a nonzero offset before growing the viewport")
	}
	version := m.transcript.version
	resize(m, 100)
	m.layout()
	if m.transcript.version != version {
		t.Fatal("height-only resize invalidated the transcript")
	}
	if !m.vp.AtTop() || !m.vp.AtBottom() {
		t.Fatalf("offset = %d, want a clamp to zero when all content fits", m.vp.YOffset())
	}
}

func TestRenderCacheEvictionPreservesOutput(t *testing.T) {
	m := model{width: 40}
	for i := 0; i < maxBlocks; i++ {
		m.addBlock(block{kind: blockToolCall, name: "read", text: fmt.Sprintf("file-%03d.go", i)})
	}
	assertCachedTranscript(t, &m)
	survivor := m.blocks[1].rendered.lines
	version := m.transcript.version
	// The block count stays constant, but every transcript key shifts.
	m.addBlock(block{kind: blockNotice, text: "replacement"})
	got := assertCachedTranscript(t, &m)
	if len(m.blocks) != maxBlocks || m.blocks[0].text != "file-001.go" {
		t.Fatalf("eviction retained the wrong blocks: count=%d first=%q", len(m.blocks), m.blocks[0].text)
	}
	if &survivor[0] != &m.blocks[0].rendered.lines[0] {
		t.Fatal("eviction discarded the surviving block's cached slice")
	}
	if m.transcript.version != version+1 {
		t.Fatalf("eviction version = %d, want %d", m.transcript.version, version+1)
	}
	if strings.Contains(strings.Join(got, "\n"), "file-000.go") {
		t.Fatal("evicted block remains in rendered output")
	}
	// Evict again with caches populated, including the new notice and its gap.
	m.addBlock(block{kind: blockToolCall, name: "read", text: "last.go"})
	assertCachedTranscript(t, &m)
}
