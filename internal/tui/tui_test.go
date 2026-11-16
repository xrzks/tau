package tui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/catalog"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// scriptProvider answers each request with the next list of chunks.
type scriptProvider struct {
	steps [][]openai.Chunk
	// sent are the requests it was given.
	sent []openai.Request
}

func (p *scriptProvider) Stream(ctx context.Context, req openai.Request) (openai.Stream, error) {
	p.sent = append(p.sent, req)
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

	return testModelWith(t, &scriptProvider{steps: steps})
}

// testModelWith is testModel with a provider the test keeps.
func testModelWith(t *testing.T, p *scriptProvider) *model {
	t.Helper()
	m := newModel(t.Context(), Options{Model: "test-model", ReasoningEffort: "low"})
	m.agent = agent.New(agent.Config{
		Provider: p,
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
	if want := "› which os?||Checking.||● bash uname -a||macOS.|"; got != want {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
}

// Each call is printed as it starts, with what it was called with, and a run
// of calls is one block set off from the answer.
func TestToolCallsReachTheScrollback(t *testing.T) {
	m := testModel(t,
		[]openai.Chunk{{Call: &openai.CallPart{ID: "c1", Name: "bash", Args: []byte(`{}`)}}},
		[]openai.Chunk{{Call: &openai.CallPart{ID: "c2", Name: "bash", Args: []byte(`{}`)}}},
		[]openai.Chunk{{Text: "Darwin, twice."}},
	)
	submitRun(t, m, "what am I on?")

	got := strings.Join(printed(m), "|")
	if want := "› what am I on?||● bash uname -a|● bash uname -a||Darwin, twice.|"; got != want {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
}

// A call line never wraps: it is cut to the width.
func TestLongCallIsTruncated(t *testing.T) {
	m := testModel(t)
	m.printCall(agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: strings.Repeat("x", 200), Started: true})

	lines := printed(m)
	if len(lines) != 1 || ansi.StringWidth(lines[0]) > 60 || !strings.HasSuffix(lines[0], "…") {
		t.Fatalf("call = %q, want one line cut to 60 columns", lines)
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

func TestNewAloneStartsNoRun(t *testing.T) {
	m := testModel(t)
	if cmd := m.submit("/new"); cmd != nil || m.run.busy() {
		t.Fatal("/new started a run")
	}
	if got := strings.Join(printed(m), "|"); got != "· new conversation" {
		t.Fatalf("scrollback = %q, want only the boundary", got)
	}
}

func TestUnknownCommandIsRefused(t *testing.T) {
	m := testModel(t)
	if cmd := m.submit("/chang"); cmd != nil || m.run.busy() {
		t.Fatal("/chang started a run; it should be refused")
	}
	if got := strings.Join(printed(m), "|"); got != "✗ unknown command /chang" {
		t.Fatalf("scrollback = %q, want the command refused", got)
	}
}

func TestIsCommand(t *testing.T) {
	for name, want := range map[string]bool{
		"/chang":     true,
		"/c":         true,
		"/exti":      true,
		"/chnages":   true,
		"/exitt":     true,
		"/quiz":      true,
		"/nwe":       true,
		"/news":      true,
		"/next":      false,
		"/tmp":       false,
		"/opt":       false,
		"/etc/hosts": false,
		"/":          false,
		"what":       false,
		"/reveiw":    true,
	} {
		if got := isCommand(name, []string{"/changes", "/exit", "/new", "/quit", "/review"}); got != want {
			t.Errorf("isCommand(%q) = %v, want %v", name, got, want)
		}
	}
}

// testCatalog writes a command and a skill under a .agents directory.
func testCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ".agents")
	write := func(path, body string) {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("commands/review.md", "---\ndescription: review a change\n---\nReview $ARGUMENTS for bugs.\n")
	write("skills/release/SKILL.md", "---\nname: release\ndescription: cut a release\n---\nTag it.\n")

	return catalog.Load(dir)
}

// A command is echoed as typed and sent as its template.
func TestCommandSendsItsTemplate(t *testing.T) {
	p := &scriptProvider{steps: [][]openai.Chunk{{{Text: "Looks fine."}}}}
	m := testModelWith(t, p)
	m.opts.Catalog = testCatalog(t)
	submitRun(t, m, "/review main.go")

	if got := printed(m)[0]; got != "› /review main.go" {
		t.Fatalf("question = %q, want it as typed", got)
	}
	if got := p.sent[0].Messages[0].Text; got != "Review main.go for bugs." {
		t.Fatalf("sent %q, want the filled template", got)
	}
}

// A skill is sent as its instructions, with the task after them.
func TestSkillSendsItsInstructions(t *testing.T) {
	p := &scriptProvider{steps: [][]openai.Chunk{{{Text: "Tagged."}}}}
	m := testModelWith(t, p)
	m.opts.Catalog = testCatalog(t)
	submitRun(t, m, "/release v1.2")

	got := p.sent[0].Messages[0].Text
	if !strings.HasPrefix(got, "Skill: release\n") || !strings.Contains(got, "Tag it.") || !strings.HasSuffix(got, "Task: v1.2") {
		t.Fatalf("sent %q, want the skill's instructions and task", got)
	}
}

// A near miss of a custom name is refused like a built-in's.
func TestNearMissOfACommandIsRefused(t *testing.T) {
	m := testModel(t)
	m.opts.Catalog = testCatalog(t)
	if cmd := m.submit("/reveiw x"); cmd != nil {
		t.Fatal("/reveiw started a run; it should be refused")
	}
}

// The menu lists built-ins and the catalog, and tab completes the choice.
func TestCommandMenuCompletes(t *testing.T) {
	m := testModel(t)
	m.opts.Catalog = testCatalog(t)
	m.input.SetValue("/re")

	// A skill is tagged, and the descriptions line up past the tag column.
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	release, review := lines[len(lines)-2], lines[len(lines)-1]
	if !strings.Contains(release, "/release  skill  cut a release") || !strings.HasSuffix(review, "review a change") ||
		strings.Contains(review, "skill") {
		t.Fatalf("menu = %q, want the skill tagged and the command not", lines)
	}
	column := func(line, text string) int { return ansi.StringWidth(line[:strings.Index(line, text)]) }
	if column(release, "cut") != column(review, "review a") {
		t.Fatalf("menu = %q, want the descriptions in one column", lines)
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m.handleKey(typeKey("tab"))
	if got := m.input.Value(); got != "/review " {
		t.Fatalf("prompt = %q, want the completed name", got)
	}
	if view := ansi.Strip(m.View().Content); strings.Contains(view, "/release") {
		t.Fatalf("view = %q, want the menu closed once arguments start", view)
	}

	m.input.SetValue("/")
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "/changes") {
		t.Fatalf("view = %q, want the built-ins listed", view)
	}
}

// What a name cannot reach is noted once, as the prompt comes up.
func TestShadowedEntriesAreNoted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".agents")
	for path, body := range map[string]string{
		"commands/changes.md":    "my changes",
		"commands/deploy.md":     "deploy command",
		"skills/deploy/SKILL.md": "deploy skill",
	} {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := newModel(t.Context(), Options{Catalog: catalog.Load(dir)})
	m.start()

	got := strings.Join(printed(m), "|")
	want := "· /changes: the built-in hides your command of the same name|· /deploy: the command hides the skill of the same name"
	if got != want {
		t.Fatalf("notes = %q, want %q", got, want)
	}
}

// A question may open with a path; only near misses of a command are refused.
func TestPathQuestionIsAsked(t *testing.T) {
	m := testModel(t)
	if cmd := m.submit("/tmp is full, what do I delete"); cmd == nil || !m.run.busy() {
		t.Fatal("a question opening with /tmp did not start a run")
	}
}

func TestCommandArgumentsAreRefused(t *testing.T) {
	for _, text := range []string{"/changes now", "/exit\nnow", "/quit please"} {
		m := testModel(t)
		if cmd := m.submit(text); cmd != nil || m.run.busy() {
			t.Fatalf("%q did something; it should be refused", text)
		}
		name, _ := firstWord(text)
		if got, want := strings.Join(printed(m), "|"), "✗ "+name+" takes no arguments"; got != want {
			t.Fatalf("scrollback = %q, want %q", got, want)
		}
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
