package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
)

const benchmarkMarkdown = "## Result\n\nSome **bold** text, `code`, and a [link](https://example.com).\n\n- first item\n- second item\n\n```go\nfmt.Println(\"hello\")\n```\n\n"

func benchmarkModel() *model {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for range 8 {
		m.transcript.add(block{kind: blockAssistantText, text: strings.Repeat(benchmarkMarkdown, 8)})
	}
	return m
}

// streamedResponseBudget bounds one 16 KB reply. The per-block cache and the
// literal text a reply streams as keep it well under this; re-rendering the
// whole transcript as Markdown on every flush overshoots it by several times.
const streamedResponseBudget = time.Second

// Each iteration streams a complete response in small provider-sized deltas.
// View is called after each message, as it is in the Bubble Tea update loop.
func BenchmarkStreamedResponse(b *testing.B) {
	for _, size := range []int{4096, 16384} {
		b.Run(fmt.Sprintf("bytes=%d", size), func(b *testing.B) {
			text := strings.Repeat(benchmarkMarkdown, size/len(benchmarkMarkdown)+1)[:size]
			b.ReportAllocs()
			b.SetBytes(int64(size))
			for b.Loop() {
				m := benchmarkModel()
				m.transcript.add(block{kind: blockUserText, text: "continue"})
				for offset := 0; offset < len(text); offset += 64 {
					m.Update(eventMsg{event: agent.Event{Kind: agent.EventTextDelta, Text: text[offset:min(offset+64, len(text))]}})
					m.View()
					// Simulate one display interval per burst of 16 deltas,
					// without including wall-clock timer waits in the benchmark.
					if (offset/64+1)%16 == 0 {
						m.Update(textFlushMsg{})
						m.View()
					}
				}
				m.Update(runDoneMsg{})
				m.View()
			}
			if size == 16384 {
				if took := b.Elapsed() / time.Duration(b.N); took > streamedResponseBudget {
					b.Fatalf("streamed %d bytes in %v, over the %v budget", size, took, streamedResponseBudget)
				}
			}
		})
	}
}

func BenchmarkRetainedTranscript(b *testing.B) {
	m := benchmarkModel()
	m.View()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.View()
	}
}
