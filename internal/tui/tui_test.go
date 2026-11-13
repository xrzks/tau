package tui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// scriptProvider answers each request with the next list of chunks.
type scriptProvider struct {
	steps [][]openai.Chunk
}

func (p *scriptProvider) Stream(ctx context.Context, _ openai.Request) (openai.Stream, error) {
	if len(p.steps) == 0 {
		return nil, errors.New("script: no more steps")
	}
	step := p.steps[0]
	p.steps = p.steps[1:]

	return &scriptStream{ctx: ctx, chunks: step}, nil
}

type scriptStream struct {
	ctx    context.Context
	chunks []openai.Chunk
}

func (s *scriptStream) Recv() (openai.Chunk, error) {
	if err := s.ctx.Err(); err != nil {
		return openai.Chunk{}, err
	}
	if len(s.chunks) == 0 {
		return openai.Chunk{}, io.EOF
	}
	c := s.chunks[0]
	s.chunks = s.chunks[1:]

	return c, nil
}

func (s *scriptStream) Close() error { return nil }

// echoTool is a bash stand-in that returns its command.
type echoTool struct{}

func (echoTool) Name() string                   { return "bash" }
func (echoTool) Schema() openai.Schema          { return openai.Schema{Name: "bash"} }
func (echoTool) Meta(json.RawMessage) tool.Meta { return tool.Meta{Offered: true, Summary: "uname -a"} }
func (echoTool) Run(context.Context, json.RawMessage) (openai.ToolOutput, error) {
	return openai.ToolOutput{Text: "Darwin"}, nil
}

// testModel is a sized model whose agent runs the script and delivers its
// events straight to the model, so a test drives a run without a program.
func testModel(t *testing.T, steps ...[]openai.Chunk) *model {
	t.Helper()
	m := newModel(t.Context(), Options{Model: "test-model", ReasoningEffort: "low"})
	m.agent = agent.New(agent.Config{
		Provider: &scriptProvider{steps: steps},
		Tools:    tool.Tools{echoTool{}},
		Model:    "test",
		Events:   func(e agent.Event) { m.handleEvent(e) },
	})
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})

	return m
}

// printed is everything queued for the scrollback, without styling.
func printed(m *model) []string {
	m.out.mu.Lock()
	defer m.out.mu.Unlock()

	var out []string
	for _, block := range m.out.pending {
		for _, line := range strings.Split(block, "\n") {
			out = append(out, strings.TrimRight(ansi.Strip(line), " "))
		}
	}

	return out
}

// submitRun runs one question to its end. The run command is the one that
// returns nil after the agent is done.
func submitRun(t *testing.T, m *model, text string) {
	t.Helper()
	m.input.SetValue(text)
	cmd := m.handleKey(typeKey("enter"))
	if cmd == nil {
		t.Fatal("enter started no run")
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		t.Fatalf("enter returned %T, want a batch", msg)
	}
	// The second command is the run itself; the first is the spinner.
	if len(batch) != 2 {
		t.Fatalf("batch has %d commands, want the spinner and the run", len(batch))
	}
	batch[1]()
	if m.run.busy() {
		t.Fatal("the run is still in flight after Done")
	}
}

func TestQuestionAndAnswerReachTheScrollbackInOrder(t *testing.T) {
	m := testModel(t, []openai.Chunk{{Text: "It is **42**."}})
	submitRun(t, m, "what is the answer?")

	got := strings.Join(printed(m), "\n")
	want := "› what is the answer?\n\nIt is 42.\n"
	if got != want {
		t.Fatalf("scrollback =\n%q\nwant\n%q", got, want)
	}
	if got := ansi.Strip(m.View().Content); strings.TrimSpace(got) != "›" {
		t.Fatalf("view = %q, want the bare prompt", got)
	}
	if m.input.Value() != "" || !m.input.Focused() {
		t.Fatalf("prompt = %q (focused %v), want it empty and ready", m.input.Value(), m.input.Focused())
	}
}

// What the model says before it reaches for a tool is printed before the
// answer, so nothing it wrote is lost and the order is the order it was said.
func TestTextBeforeAToolCallIsPrintedFirst(t *testing.T) {
	m := testModel(t,
		[]openai.Chunk{{Text: "Checking."}, {Call: &openai.CallPart{ID: "c1", Name: "bash", Args: []byte(`{}`)}}},
		[]openai.Chunk{{Text: "macOS."}},
	)
	submitRun(t, m, "which os?")

	got := strings.Join(printed(m), "|")
	if want := "› which os?||Checking.||macOS.|"; got != want {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
}

// The question is echoed as typed: Markdown in a prompt is not rendered.
func TestQuestionStaysLiteral(t *testing.T) {
	m := testModel(t, []openai.Chunk{{Text: "ok"}})
	submitRun(t, m, "is **this** bold?")

	if got := printed(m)[0]; got != "› is **this** bold?" {
		t.Fatalf("question = %q, want it literal", got)
	}
}

func TestStatusLineNamesTheStep(t *testing.T) {
	m := testModel(t)
	m.run.begin(t.Context())
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: "go version", Started: true}})

	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "bash: go version") {
		t.Fatalf("view = %q, want the call on the status line", got)
	}

	// Once the answer streams, the status line gives way to it.
	m.handleEvent(agent.Event{Kind: agent.EventText, Text: "go1.27"})
	if got := ansi.Strip(m.View().Content); strings.Contains(got, "bash") || !strings.Contains(got, "go1.27") {
		t.Fatalf("view = %q, want the streamed answer only", got)
	}
}

func TestErrorsAreReported(t *testing.T) {
	m := testModel(t)
	submitRun(t, m, "hi")

	if got := strings.Join(printed(m), "|"); !strings.Contains(got, "✗ script: no more steps") {
		t.Fatalf("scrollback = %q, want the error", got)
	}
}

func TestNewStartsAFreshConversation(t *testing.T) {
	m := testModel(t, []openai.Chunk{{Text: "one"}}, []openai.Chunk{{Text: "two"}})
	submitRun(t, m, "first")
	submitRun(t, m, "/new second")

	got := strings.Join(printed(m), "|")
	if !strings.Contains(got, "· new conversation|› second||two") {
		t.Fatalf("scrollback = %q, want the boundary before the second question", got)
	}
}

func TestCtrlCClearsThenQuits(t *testing.T) {
	m := testModel(t)
	ctrlC := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}

	m.input.SetValue("draft")
	m.handleKey(ctrlC)
	if m.input.Value() != "" || m.quitting {
		t.Fatalf("value = %q, quitting = %v; want the draft cleared first", m.input.Value(), m.quitting)
	}
	m.handleKey(ctrlC)
	if !m.quitting {
		t.Fatal("ctrl+c on an empty prompt did not quit")
	}
	if m.View().Content != "" {
		t.Fatalf("view = %q, want nothing left on screen", m.View().Content)
	}
}

func TestCtrlTCyclesTheEffort(t *testing.T) {
	m := testModel(t)
	for _, want := range []string{"high", "max", "low"} {
		m.handleKey(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
		if m.effort != want {
			t.Fatalf("effort = %q, want %q", m.effort, want)
		}
	}
	if got := strings.Join(printed(m), "|"); got != "· thinking: high|· thinking: max|· thinking: low" {
		t.Fatalf("scrollback = %q, want each change noted", got)
	}
}

func TestStartPrintsNoticesHistoryAndSendsTheFirstQuestion(t *testing.T) {
	m := newModel(t.Context(), Options{
		Notices: []string{"continuing session s1"},
		History: []openai.Message{
			{Role: openai.RoleUser, Text: "old question"},
			{Role: openai.RoleAssistant, Text: "checking"},
			{Role: openai.RoleTool},
			{Role: openai.RoleAssistant, Text: "old answer"},
		},
		First: "follow up",
	})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})

	if got := strings.Join(printed(m), "|"); got != "· continuing session s1|› old question||old answer|" {
		t.Fatalf("scrollback = %q", got)
	}
	if msg, ok := cmd().(startMsg); !ok || msg.text != "follow up" {
		t.Fatalf("start command = %#v, want the first question", msg)
	}
}

// The printer keeps the order lines were queued in and quits only once what
// was queued before the quit is out.
func TestPrinterQuitsAfterWhatWasQueued(t *testing.T) {
	p := newPrinter()
	p.push("a")
	p.push("b")
	p.quit()
	p.push("c")

	var (
		mu  sync.Mutex
		got []string
	)
	quit := make(chan struct{})
	go p.run(make(chan struct{}), func(args ...any) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, args[0].(string))
	}, func() { close(quit) })
	<-quit

	mu.Lock()
	defer mu.Unlock()
	if strings.Join(got, ",") != "a,b" {
		t.Fatalf("printed %q, want a and b only", got)
	}
}
