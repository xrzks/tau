package tui

import (
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

// usage is a step's last chunk: its token accounting.
func usage(in, out int) openai.Chunk {
	return openai.Chunk{Usage: &openai.Usage{In: in, Out: out}}
}

// promptRow is the last row of the screen: the prompt with the session at its
// end.
func promptRow(m *model) string {
	lines := strings.Split(viewText(m), "\n")

	// The last row is the box's foot; the label ends the row over it, a
	// space short of the frame.
	return strings.TrimSuffix(lines[len(lines)-2], " │")
}

func TestContextPercent(t *testing.T) {
	for _, tc := range []struct {
		used, window, want int
	}{
		{used: 0, window: 1000, want: 0},
		{used: 500, window: 0, want: 0},
		{used: 1, window: 1000, want: 1},
		{used: 620, window: 1000, want: 62},
		{used: 799, window: 1000, want: 79},
		{used: 800, window: 1000, want: 80},
		{used: 1000, window: 1000, want: 100},
		{used: 5000, window: 1000, want: 100},
	} {
		if got := contextPercent(tc.used, tc.window); got != tc.want {
			t.Errorf("contextPercent(%d, %d) = %d, want %d", tc.used, tc.window, got, tc.want)
		}
	}
}

func TestMeterShowsHowFullTheContextIs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		used   int
		window int
		label  string
		warn   bool
	}{
		{name: "fresh session", used: 0, window: 1000, label: "test-model · low"},
		{name: "no window", used: 500, window: 0, label: "test-model · low"},
		{name: "barely used", used: 3, window: 1000, label: "test-model · low · " + meterBar(1, 8) + " 1%"},
		{name: "in use", used: 620, window: 1000, label: "test-model · low · " + meterBar(62, 8) + " 62%"},
		{name: "just below the warning", used: 799, window: 1000, label: "test-model · low · " + meterBar(79, 8) + " 79%"},
		{name: "warning", used: 800, window: 1000, label: "test-model · low · " + meterBar(80, 8) + " 80%", warn: true},
		{name: "over the window", used: 1500, window: 1000, label: "test-model · low · " + meterBar(100, 8) + " 100%", warn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testModel(t)
			m.opts.ContextWindow = tc.window
			m.setContext(tc.used)

			if row := promptRow(m); !strings.HasSuffix(row, tc.label+" ") || strings.Contains(row, tc.label+" · ") {
				t.Fatalf("prompt = %q, want it to end with %q", row, tc.label)
			}
			if m.meterWarning() != tc.warn {
				t.Fatalf("warning = %v, want %v", m.meterWarning(), tc.warn)
			}
		})
	}
}

// The meter follows each step, keeps the prompt's width while its digits
// change, and goes with /new.
func TestMeterFollowsTheConversation(t *testing.T) {
	m := testModel(t,
		[]openai.Chunk{{Call: &openai.CallPart{ID: "c1", Name: "bash", Args: []byte(`{}`)}}, usage(40, 5)},
		[]openai.Chunk{{Text: "Darwin"}, usage(90, 10)},
	)
	m.opts.ContextWindow = 1000
	width := m.input.Width()

	submitRun(t, m, "which os?")
	if row := promptRow(m); !strings.HasSuffix(row, "] 10% ") {
		t.Fatalf("prompt = %q, want the latest step's prompt and completion as 10%%", row)
	}
	shown := m.input.Width()
	if shown >= width {
		t.Fatalf("prompt width = %d, want room made for the meter (was %d)", shown, width)
	}
	m.setContext(5)
	if m.input.Width() != shown {
		t.Fatalf("a shorter meter changed the prompt's width from %d to %d", shown, m.input.Width())
	}

	m.submit("/new")
	if row := promptRow(m); strings.Contains(row, "%") || m.input.Width() != width {
		t.Fatalf("prompt = %q, width %d; want the meter gone with the conversation", row, m.input.Width())
	}
}

// A continued or resumed conversation shows the meter its last step left.
func TestMeterComesBackWithAResumedConversation(t *testing.T) {
	history := []openai.Message{
		{Role: openai.RoleUser, Text: "q"},
		{Role: openai.RoleAssistant, Text: "a", Usage: &openai.Usage{In: 500, Out: 20}},
		{Role: openai.RoleUser, Text: "q2"},
		// A step cut short reported nothing, so the one before it counts.
		{Role: openai.RoleAssistant, Text: "partial"},
	}
	if got := contextTokens(history); got != 520 {
		t.Fatalf("contextTokens = %d, want 520", got)
	}

	m := testModel(t)
	m.opts.ContextWindow = 1000
	m.opts.History = history
	m.start()
	if row := promptRow(m); !strings.HasSuffix(row, "] 52% ") {
		t.Fatalf("prompt = %q, want the continued session's 52%%", row)
	}

	r, _ := resumeModel(t)
	r.opts.ContextWindow = 1000
	r.setContext(900)
	r.submit("/resume")
	r.handleKey(typeKey("enter"))
	if row := promptRow(r); strings.Contains(row, "%") {
		t.Fatalf("prompt = %q, want no meter for a session that reported no usage", row)
	}
}

// /compact asks for a summary without tools, puts it in the conversation's
// place, and leaves the review the next question carries as it was.
func TestCompactContinuesFromTheSummary(t *testing.T) {
	p := &scriptProvider{steps: [][]openai.Chunk{
		{{Text: "one"}, usage(700, 50)},
		{{Text: "Goal: the server, in main.go."}, usage(760, 20)},
		{{Text: "two"}},
	}}
	m := testModelWith(t, p)
	m.opts.ContextWindow = 1000
	submitRun(t, m, "first")
	if row := promptRow(m); !strings.HasSuffix(row, "] 75% ") {
		t.Fatalf("prompt = %q, want 75%%", row)
	}
	m.report = "[review]\n- a.go: kept\n[/review]"

	submitRun(t, m, "/compact the server")

	if tools := p.sent[1].Tools; len(tools) != 0 {
		t.Fatalf("the compaction offered %d tools", len(tools))
	}
	if ask := p.sent[1].Messages[2].Text; !strings.HasSuffix(ask, "focus on: the server") {
		t.Fatalf("compaction request = %q, want the focus", ask)
	}
	got := strings.Join(printed(m), "|")
	want := "> first||one||> /compact the server||:: conversation compacted: the model continues from its summary|"
	if got != want {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
	if row := promptRow(m); strings.Contains(row, "%") {
		t.Fatalf("prompt = %q, want the meter hidden until the next step", row)
	}
	if m.compacting || m.input.Placeholder != idlePlaceholder {
		t.Fatalf("compacting = %v, placeholder = %q; want the prompt idle", m.compacting, m.input.Placeholder)
	}

	submitRun(t, m, "second")
	sent := p.sent[2].Messages
	if len(sent) != 3 || sent[0].Text != agent.CompactNote || sent[1].Text != "Goal: the server, in main.go." {
		t.Fatalf("next request = %+v, want the summary first", sent)
	}
	if q := sent[2].Text; !strings.HasPrefix(q, "[review]") || !strings.HasSuffix(q, "second") {
		t.Fatalf("question = %q, want the review kept for it", q)
	}
}

func TestCompactWithNothingToCompact(t *testing.T) {
	m := testModel(t)
	if cmd := m.submit("/compact"); cmd != nil || m.run.busy() || m.compacting {
		t.Fatal("/compact started work with no conversation")
	}
	if got := strings.Join(printed(m), "|"); got != ":: nothing to compact yet|" {
		t.Fatalf("scrollback = %q, want the note", got)
	}
}

// A failed compaction says so and keeps the conversation.
func TestCompactFailureIsReported(t *testing.T) {
	m := testModel(t, []openai.Chunk{{Text: "one"}})
	submitRun(t, m, "first")
	submitRun(t, m, "/compact")

	got := strings.Join(printed(m), "|")
	if !strings.Contains(got, "!! script: no more steps") || strings.Contains(got, "compacted") {
		t.Fatalf("scrollback = %q, want the error and no compaction", got)
	}
	if m.compacting {
		t.Fatal("still compacting after the failure")
	}
}

// /compact typed during a run waits for it, like every /name; what is typed
// while it compacts waits for the summary rather than steering it.
func TestCompactDuringARunIsQueued(t *testing.T) {
	m := testModel(t, []openai.Chunk{{Text: "one"}}, []openai.Chunk{{Text: "summary"}})
	m.startRun("first")
	m.input.SetValue("/compact")
	m.handleKey(typeKey("enter"))
	if len(m.steers) != 0 || len(m.followUps) != 1 || m.followUps[0] != "/compact" {
		t.Fatalf("steers = %q, follow-ups = %q, want /compact queued", m.steers, m.followUps)
	}
	m.followUps = nil
	m.run.end()

	submitRun(t, m, "first")
	cmd := m.submit("/compact")
	if cmd == nil || !m.compacting || !m.run.busy() || m.input.Placeholder != compactPlaceholder {
		t.Fatalf("compacting = %v, busy = %v, placeholder = %q", m.compacting, m.run.busy(), m.input.Placeholder)
	}
	m.input.SetValue("and then?")
	m.handleKey(typeKey("enter"))
	if len(m.steers) != 0 || len(m.followUps) != 1 || m.agent.Unsteer() != nil {
		t.Fatalf("steers = %q, follow-ups = %q, want the message queued", m.steers, m.followUps)
	}
}

// A resumed conversation that was compacted shows the boundary and the summary
// in place of the request for it.
func TestResumedCompactionShowsTheBoundary(t *testing.T) {
	m := testModel(t)
	m.opts.History = []openai.Message{
		{Role: openai.RoleUser, Text: agent.CompactNote},
		{Role: openai.RoleAssistant, Text: "Goal: the server."},
		{Role: openai.RoleUser, Text: "which port?"},
		{Role: openai.RoleAssistant, Text: "8080"},
	}
	m.start()

	got := strings.Join(printed(m), "|")
	want := ":: conversation compacted: the model continues from this summary||Goal: the server.||> which port?||8080|"
	if got != want {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
}
