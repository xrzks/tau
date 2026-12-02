package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// newSessionID names the session /new starts in a test model.
const newSessionID = "20261124T120000.000-1"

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
	newAgent := func() *agent.Agent {
		return agent.New(agent.Config{
			Provider: p,
			Tools:    tool.Tools{echoTool{}},
			Model:    "test",
			Events:   func(e agent.Event) { m.handleEvent(e) },
		})
	}
	m.agent = newAgent()
	// /new starts a session of its own, empty: the transcript and the lock
	// behind it are the front end's business, which this model has none of.
	m.opts.New = func() (Resumed, error) {
		return Resumed{
			ID:       newSessionID,
			NewAgent: func(agent.Events, tool.Asker) *agent.Agent { return newAgent() },
		}, nil
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})

	return m
}

// column is the screen column sub starts in within line.
func column(line, sub string) int {
	i := strings.Index(line, sub)
	if i < 0 {
		return -1
	}

	return ansi.StringWidth(line[:i])
}

// The prompt sits in its box at the foot of the screen from the start, and
// the menu opens over it.
func TestPromptSitsAtTheFoot(t *testing.T) {
	m := testModel(t)
	lines := strings.Split(viewText(m), "\n")
	if len(lines) != 20 {
		t.Fatalf("view is %d rows, want the screen's 20", len(lines))
	}
	prompt := len(lines) - 2
	if last := promptRow(m); !strings.Contains(last, "│  > ") || !strings.HasSuffix(last, "test-model · low ") ||
		!strings.Contains(lines[prompt-1], "╭─") || !strings.HasPrefix(lines[prompt+1], "  ╰─") {
		t.Fatalf("view = %q, want the prompt boxed at the foot", lines)
	}

	m.opts.Catalog = testCatalog(t)
	m.input.SetValue("/re")
	menu := strings.Split(viewText(m), "\n")
	if !strings.Contains(menu[prompt], "> /re") || !strings.Contains(menu[prompt-1], "╭─") ||
		!strings.Contains(menu[prompt-4], "> /resume") ||
		column(menu[prompt-4], "/resume") != column(menu[prompt-3], "/release") ||
		column(menu[prompt-3], "/release") != column(menu[prompt-2], "/review") {
		t.Fatalf("view = %q, want the menu over the box, lined up with the prompt", menu)
	}

	m.printQuestion("hi")
	lines = strings.Split(viewText(m), "\n")
	if last := promptRow(m); !strings.Contains(last, "│  > ") || !strings.HasSuffix(last, "test-model · low ") ||
		!strings.HasPrefix(lines[len(lines)-1], "  ╰─") {
		t.Fatalf("view = %q, want the prompt still at the foot after a question", lines)
	}
}

// printed is the transcript, without styling.
func printed(m *model) []string {
	var out []string
	for _, line := range m.log.rows(m.renderWidth()) {
		out = append(out, strings.TrimRight(ansi.Strip(line), " "))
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
	want := "> what is the answer?\n\nIt is 42.\n"
	if got != want {
		t.Fatalf("scrollback =\n%q\nwant\n%q", got, want)
	}
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "> "+idlePlaceholder) || strings.Contains(got, spinnerFrames[0]) {
		t.Fatalf("view = %q, want an idle prompt", got)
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
	if want := "> which os?||Checking.||[#] bash uname -a||macOS.|"; got != want {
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
	if want := "> what am I on?||[#] bash uname -a|[#] bash uname -a||Darwin, twice.|"; got != want {
		t.Fatalf("scrollback = %q, want %q", got, want)
	}
}

// A call line never wraps: it is cut to the width.
func TestLongCallIsTruncated(t *testing.T) {
	m := testModel(t)
	m.printCall(agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: strings.Repeat("x", 200), Started: true})

	lines := printed(m)
	if width := m.renderWidth(); len(lines) != 1 || ansi.StringWidth(lines[0]) > width || !strings.HasSuffix(lines[0], "…") {
		t.Fatalf("call = %q, want one line cut to %d columns", lines, width)
	}
}

// The question is echoed as typed: Markdown in a prompt is not rendered.
func TestQuestionStaysLiteral(t *testing.T) {
	m := testModel(t, []openai.Chunk{{Text: "ok"}})
	submitRun(t, m, "is **this** bold?")

	if got := printed(m)[0]; got != "> is **this** bold?" {
		t.Fatalf("question = %q, want it literal", got)
	}
}

// The model's text reaches the terminal without its escape sequences, while
// the styling tau adds around it stays.
func TestModelTextLosesControlCharacters(t *testing.T) {
	const osc = "\x1b]52;c;eA==\x07"
	m := testModel(t,
		[]openai.Chunk{{Call: &openai.CallPart{ID: "c1", Name: "bash" + osc, Args: []byte(`{}`)}}},
		[]openai.Chunk{{Text: "It is **42**." + osc}},
	)
	submitRun(t, m, "what?"+osc)
	m.printCall(agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: "echo " + osc, Started: true})
	m.print(noteLine("notice " + osc))

	raw := strings.Join(m.log.rows(m.renderWidth()), "\n")
	if strings.Contains(raw, "\x1b]52") {
		t.Fatalf("scrollback carries the model's escape sequence: %q", raw)
	}
	if !strings.Contains(raw, "\x1b[") {
		t.Fatal("scrollback lost tau's own styling")
	}
	if got := strings.Join(printed(m), "|"); !strings.Contains(got, "It is 42.]52;c;eA==") {
		t.Fatalf("scrollback = %q, want the answer with the escape dropped", got)
	}

	if got := styleDiffLine("+x" + osc); strings.Contains(got, "\x1b]52") {
		t.Fatalf("diff line = %q, want the escape dropped", got)
	}
}

// A run that starts while the last one's tick is still on its way keeps one
// spinner: the old tick stops rather than run alongside the new one.
func TestSpinnerTicksFollowTheLatestRun(t *testing.T) {
	m := testModel(t)
	m.startRun("one")
	old := m.runs
	m.handleEvent(agent.Event{Kind: agent.EventDone})
	m.startRun("two")

	if _, cmd := m.Update(spinnerTickMsg{run: old}); cmd != nil {
		t.Fatal("a tick of the finished run scheduled another")
	}
	if _, cmd := m.Update(spinnerTickMsg{run: m.runs}); cmd == nil {
		t.Fatal("the running run's tick stopped")
	}
}

// While a run works, the prompt keeps its >, and the only spinner is the one
// leading the status row under the answer.
func TestBusyPromptKeepsThePrompt(t *testing.T) {
	m := testModel(t)
	idle := ansi.Strip(m.View().Content)
	if !strings.Contains(idle, "> "+idlePlaceholder) {
		t.Fatalf("view = %q, want an idle prompt", idle)
	}

	m.startRun("")
	got := ansi.Strip(m.View().Content)
	if !strings.Contains(got, "> "+busyPlaceholder) {
		t.Fatalf("view = %q, want the prompt to stay >", got)
	}
	if n := strings.Count(got, pulsePlain(m.frame)); n != 1 {
		t.Fatalf("view = %q, want one pulse, found %d", got, n)
	}
	if !strings.HasPrefix(lastRow(m), pulsePlain(m.frame)+" ") {
		t.Fatalf("last row = %q, want the pulse leading it", lastRow(m))
	}

	m.frame = 4
	m.Update(spinnerTickMsg{run: m.runs})
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, pulsePlain(5)+" ") {
		t.Fatalf("view = %q, want the next frame", got)
	}
}

// lastRow is the transcript's last row, without styling: the line the run
// says what it is doing on.
func lastRow(m *model) string {
	rows := m.rows()
	return ansi.Strip(rows[len(rows)-1])
}

// While the model thinks, the transcript's last line says so, where the answer
// will appear, and nothing over the prompt repeats it.
func TestThinkingShowsInTheTranscript(t *testing.T) {
	m := testModel(t)
	if got := ansi.Strip(m.View().Content); strings.Contains(got, "thinking") {
		t.Fatalf("view = %q, want no indicator when idle", got)
	}

	m.startRun("")
	if got, want := lastRow(m), pulsePlain(m.frame)+" thinking"; got != want {
		t.Fatalf("last row = %q, want %q", got, want)
	}
	if got := ansi.Strip(m.bottomView()); strings.Contains(got, "thinking") {
		t.Fatalf("bottom = %q, want nothing about the run under the transcript", got)
	}

	// The ticks keep the indicator moving without changing what it says.
	m.Update(spinnerTickMsg{run: m.runs})
	if got, want := lastRow(m), pulsePlain(1)+" thinking"; got != want {
		t.Fatalf("last row = %q, want %q after a tick", got, want)
	}

	// Once the answer streams, the answer ends the transcript above the status,
	// which says what the model is doing.
	m.handleEvent(agent.Event{Kind: agent.EventText, Text: "42"})
	if got, want := lastRow(m), pulsePlain(1)+" writing · ↓ 2"; got != want {
		t.Fatalf("last row = %q, want the model writing", got)
	}
	if got := ansi.Strip(m.View().Content); strings.Contains(got, "thinking") {
		t.Fatalf("view = %q, want the indicator replaced by the answer", got)
	}
}

// A tool call spins on the line it was announced on, so the command is said
// once: the call line is the run's status while the tool runs.
func TestRunningCallSpinsOnItsOwnLine(t *testing.T) {
	m := testModel(t)
	m.run.begin(t.Context())
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: "go version", Started: true}})

	if got, want := lastRow(m), spinnerFrames[m.spinner]+" bash go version"; got != want {
		t.Fatalf("last row = %q, want the call the run is on", got)
	}
	if got := ansi.Strip(m.View().Content); strings.Count(got, "go version") != 1 {
		t.Fatalf("view = %q, want the command once", got)
	}
	if got := ansi.Strip(m.bottomView()); strings.Contains(got, "bash") {
		t.Fatalf("bottom = %q, want the step under the transcript", got)
	}

	// When the call ends, its mark settles and the status row says the model
	// is thinking again.
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "bash"}}})
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "[#] bash go version") {
		t.Fatalf("view = %q, want the call at rest", got)
	}
	if got, want := lastRow(m), pulsePlain(m.frame)+" thinking"; got != want {
		t.Fatalf("last row = %q, want the model thinking", got)
	}

	// Once the answer streams, the answer ends the transcript and the status
	// under it says the model is writing.
	m.handleEvent(agent.Event{Kind: agent.EventText, Text: "go1.27"})
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "go1.27") {
		t.Fatalf("view = %q, want the streamed answer", got)
	}
	if got, want := lastRow(m), pulsePlain(m.frame)+" writing · ↓ 6"; got != want {
		t.Fatalf("last row = %q, want the model writing", got)
	}
}

// A batch of calls spins every line it announced, and each settles as its own
// result arrives.
func TestParallelCallsSpinUntilTheyFinish(t *testing.T) {
	m := testModel(t)
	m.run.begin(t.Context())
	for _, id := range []string{"c1", "c2"} {
		m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{ID: id, Name: "bash"}, Started: true}})
	}
	if got := ansi.Strip(m.View().Content); strings.Count(got, spinnerFrames[m.spinner]) != 2 {
		t.Fatalf("view = %q, want a spinner on each running call", got)
	}

	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{ID: "c1", Name: "bash"}}})
	got := ansi.Strip(m.View().Content)
	if n := strings.Count(got, spinnerFrames[m.spinner]); n != 1 {
		t.Fatalf("view = %q, want the finished call settled, found %d spinners", got, n)
	}
	if !strings.Contains(got, "[#] bash") {
		t.Fatalf("view = %q, want the finished call at rest", got)
	}
}

// The status line counts what the stream delivered, so a live run shows
// progress the clock cannot fake.
func TestStatusRowCountsStreamedCharacters(t *testing.T) {
	m := testModel(t)
	m.startRun("")
	m.handleEvent(agent.Event{Kind: agent.EventText, Text: "héllo"})

	if got, want := lastRow(m), pulsePlain(m.frame)+" writing · ↓ 5"; got != want {
		t.Fatalf("last row = %q, want %q", got, want)
	}
}

// A stream that goes quiet freezes and dims the spinner and says how long it
// has been since the last token, so a dead stream cannot pass for a busy one.
func TestStatusRowDetectsAStall(t *testing.T) {
	m := testModel(t)
	m.startRun("")
	m.lastEvent = time.Now().Add(-stallAfter - time.Second)
	frame, pulse := m.spinner, m.frame

	if _, cmd := m.Update(spinnerTickMsg{run: m.runs}); cmd == nil {
		t.Fatal("the stalled run's tick stopped")
	}
	if m.spinner != frame {
		t.Fatalf("spinner advanced to %d while stalled, want it frozen at %d", m.spinner, frame)
	}
	got := lastRow(m)
	if !strings.Contains(got, pulsePlain(pulse)+" waiting on model") {
		t.Fatalf("last row = %q, want the frozen spinner and the wait", got)
	}
	if !strings.Contains(got, "since last token") {
		t.Fatalf("last row = %q, want the time since the last token", got)
	}

	// One event is enough to bring the indicator back.
	m.handleEvent(agent.Event{Kind: agent.EventText, Text: "late"})
	if m.stalled() {
		t.Fatal("the run still reads as stalled after an event")
	}
	if got := lastRow(m); !strings.Contains(got, "writing") {
		t.Fatalf("last row = %q, want the run working again", got)
	}
}

// A quiet model during a tool call is not a stall: the tool is what is
// running, and the stream has nothing to say until it returns.
func TestToolCallIsNotAStall(t *testing.T) {
	m := testModel(t)
	m.startRun("")
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "bash"}, Started: true}})
	m.lastEvent = time.Now().Add(-stallAfter - time.Second)

	if m.stalled() {
		t.Fatal("a running tool call reads as a stalled stream")
	}
}

// The status row sits under the answer, not over the prompt, so a run's step
// pushes neither the prompt nor the panel under the transcript around.
func TestRunStatusStaysOutOfTheBottomPanel(t *testing.T) {
	m := testModel(t)
	rows := len(strings.Split(m.bottomView(), "\n"))

	m.startRun("")
	m.handleEvent(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: "go version", Started: true}})
	bottom := ansi.Strip(m.bottomView())
	if got := len(strings.Split(bottom, "\n")); got != rows {
		t.Fatalf("bottom has %d rows, want %d: the run's status belongs in the transcript", got, rows)
	}
	if strings.Contains(bottom, "bash") {
		t.Fatalf("bottom = %q, want no step over the prompt", bottom)
	}
}

func TestErrorsAreReported(t *testing.T) {
	m := testModel(t)
	submitRun(t, m, "hi")

	if got := strings.Join(printed(m), "|"); !strings.Contains(got, "!! script: no more steps") {
		t.Fatalf("scrollback = %q, want the error", got)
	}
}

func TestNewStartsAFreshConversation(t *testing.T) {
	m := testModel(t, []openai.Chunk{{Text: "one"}}, []openai.Chunk{{Text: "two"}})
	submitRun(t, m, "first")
	after := m.agent
	submitRun(t, m, "/new second")

	if m.agent == after {
		t.Fatal("/new left the agent of the old conversation running")
	}
	got := strings.Join(printed(m), "|")
	if !strings.HasPrefix(got, ":: new session "+newSessionID+"|> second||two") {
		t.Fatalf("scrollback = %q, want the screen cleared down to the boundary before the second question", got)
	}
}

func TestNewAloneStartsNoRun(t *testing.T) {
	m := testModel(t)
	if cmd := m.submit("/new"); cmd != nil || m.run.busy() {
		t.Fatal("/new started a run")
	}
	if got := strings.Join(printed(m), "|"); got != ":: new session "+newSessionID {
		t.Fatalf("scrollback = %q, want only the boundary", got)
	}
}

func TestUnknownCommandIsRefused(t *testing.T) {
	m := testModel(t)
	if cmd := m.submit("/chang"); cmd != nil || m.run.busy() {
		t.Fatal("/chang started a run; it should be refused")
	}
	if got := strings.Join(printed(m), "|"); got != "!! unknown command /chang" {
		t.Fatalf("scrollback = %q, want the command refused", got)
	}
}

// A refused prompt goes back where it was typed, so a typo in front of a long
// question costs a fix, not the question.
func TestRefusedPromptComesBack(t *testing.T) {
	m := testModel(t)
	m.input.SetValue("/nwe what is\nthe capital of France?")
	m.handleKey(typeKey("enter"))
	if m.run.busy() {
		t.Fatal("a near miss started a run")
	}
	if got, want := m.input.Value(), "/nwe what is\nthe capital of France?"; got != want {
		t.Fatalf("prompt = %q, want the refused text back", got)
	}

	// A refused follow-up comes back ahead of what is typed meanwhile.
	m.input.SetValue("draft")
	m.submit("/exit now")
	if got, want := m.input.Value(), "/exit now\n\ndraft"; got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}
}

func TestIsCommand(t *testing.T) {
	for name, want := range map[string]bool{
		"/chang":     true,
		"/c":         true,
		"/exti":      true,
		"/chnages":   true, //nolint:misspell // deliberate typo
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
		"/reveiw":    true, //nolint:misspell // deliberate typo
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

	if got := printed(m)[0]; got != "> /review main.go" {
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
	if cmd := m.submit("/reveiw x"); cmd != nil { //nolint:misspell // deliberate typo
		t.Fatal("/reveiw started a run; it should be refused") //nolint:misspell // deliberate typo
	}
}

// The menu lists built-ins and the catalog, and tab completes the choice.
func TestCommandMenuCompletes(t *testing.T) {
	m := testModel(t)
	m.opts.Catalog = testCatalog(t)
	m.input.SetValue("/re")

	// A skill is tagged, and the descriptions line up past the tag column.
	// The prompt is the row over the box's foot; the menu over the box marks
	// its choice with a › too.
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	prompt := len(lines) - 2
	if !strings.Contains(lines[prompt], "│  > /re") || prompt < 4 {
		t.Fatalf("view = %q, want the menu over the prompt", lines)
	}
	release, review := lines[prompt-3], lines[prompt-2]
	if !strings.Contains(release, "/release  skill  cut a release") || !strings.HasSuffix(review, "review a change") ||
		strings.Contains(review, "skill") {
		t.Fatalf("menu = %q, want the skill tagged and the command not", lines)
	}
	column := func(line, text string) int { return ansi.StringWidth(line[:strings.Index(line, text)]) }
	if column(release, "cut") != column(review, "review a") {
		t.Fatalf("menu = %q, want the descriptions in one column", lines)
	}
	// The built-in /resume comes first, so /review is two rows down.
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyDown})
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
	project := filepath.Join(t.TempDir(), ".agents")
	for path, body := range map[string]string{
		filepath.Join(dir, "commands/changes.md"):         "my changes",
		filepath.Join(dir, "commands/deploy.md"):          "deploy command",
		filepath.Join(dir, "skills/deploy/SKILL.md"):      "deploy skill",
		filepath.Join(dir, "commands/review.md"):          "my review",
		filepath.Join(project, "commands/review.md"):      "project review",
		filepath.Join(dir, "skills/release/SKILL.md"):     "my release",
		filepath.Join(project, "skills/release/SKILL.md"): "project release",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := newModel(t.Context(), Options{Catalog: catalog.Load(dir, project)})
	m.start()

	got := strings.Join(printed(m), "|")
	want := ":: /changes: the built-in hides your command of the same name|:: /deploy: the command hides the skill of the same name" +
		"|:: /release: the project's skill hides your skill of the same name|:: /review: the project's command hides your command of the same name"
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
		if got, want := strings.Join(printed(m), "|"), "!! "+name+" takes no arguments"; got != want {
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
	m.handleKey(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "test-model · high") {
		t.Fatalf("view = %q, want the level in the footer", got)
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
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})

	if got := strings.Join(printed(m), "|"); got != ":: continuing session s1|> old question||checking||old answer|" {
		t.Fatalf("scrollback = %q", got)
	}
	if msg, ok := cmd().(startMsg); !ok || msg.text != "follow up" {
		t.Fatalf("start command = %#v, want the first question", msg)
	}
}

// The printer keeps the order lines were queued in and quits only once what
// was queued before the quit is out.
// Stopping during a run, as a signal does through Run's context, cancels it
// and waits for it to finish before leaving, so its commands are killed and its
// transcript completed first.
func TestStopWaitsForTheRunToFinish(t *testing.T) {
	m := testModel(t)
	m.startRun("hi")

	_, cmd := m.Update(stopMsg{})
	if cmd == nil || !m.quitting || !m.stopped {
		t.Fatalf("cmd = %v, quitting = %v, stopped = %v; want a wait for the run", cmd != nil, m.quitting, m.stopped)
	}
	if m.run.cancel == nil {
		t.Fatal("the run was dropped before it finished")
	}

	if !isQuit(m.handleEvent(agent.Event{Kind: agent.EventDone, Err: context.Canceled})) {
		t.Fatal("the run finished but tau stays")
	}
	if m.run.busy() {
		t.Fatal("a follow-up started while quitting")
	}
}

// A run that does not finish in time is left behind.
func TestQuitGivesUpOnAStuckRun(t *testing.T) {
	m := testModel(t)
	m.startRun("hi")
	m.Update(stopMsg{})
	if _, cmd := m.Update(quitNowMsg{}); !isQuit(cmd) {
		t.Fatal("the grace ran out but tau stays")
	}
}

// isQuit reports whether cmd ends the program.
func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)

	return ok
}

// The screen fills the terminal exactly, whatever the transcript holds.
func TestScreenFillsTheTerminal(t *testing.T) {
	m := testModel(t)
	for _, n := range []int{0, 5, 50} {
		for i := range n {
			m.print(fmt.Sprintf("line %d", i))
		}
		if rows := strings.Count(m.View().Content, "\n") + 1; rows != 20 {
			t.Fatalf("%d lines: screen has %d rows, want 20", n, rows)
		}
	}
}

// Scrolling up holds the view while new rows arrive, and scrolling back down
// follows the end again.
func TestScrollHoldsTheViewUntilItReachesTheEnd(t *testing.T) {
	m := testModel(t)
	for i := range 50 {
		m.print(fmt.Sprintf("line %d", i))
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if !m.log.scrolled {
		t.Fatal("pgup did not scroll")
	}
	before := ansi.Strip(m.View().Content)
	m.print("new line")
	if got := ansi.Strip(m.View().Content); strings.Contains(got, "new line") || !strings.Contains(got, "↓") {
		t.Fatalf("view = %q, want it held where it was", got)
	} else if got != before {
		t.Fatalf("view moved from\n%q\nto\n%q", before, got)
	}
	for range 10 {
		m.handleKey(tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	if m.log.scrolled || !strings.Contains(ansi.Strip(m.View().Content), "new line") {
		t.Fatal("pgdn to the end did not follow it again")
	}
}

// The session at the end of the prompt never covers what was typed, even on a
// screen too narrow for both, and the arrow a scrolled view adds to it does
// not reflow the prompt.
func TestPromptLineKeepsTheTextAndItsWidth(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	for i := range 50 {
		m.print(fmt.Sprintf("line %d", i))
	}
	m.input.SetValue("alpha bravo\ncharlie delta echo foxtrot")

	// prompt is the prompt's rows in the box at the foot of the screen, with
	// what was typed in them run together.
	prompt := func() ([]string, string) {
		t.Helper()
		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		rows := lines[len(lines)-1-m.input.Height() : len(lines)-1]
		for _, row := range rows {
			if w := ansi.StringWidth(row); w > 40 {
				t.Fatalf("prompt row %q is %d wide, want at most the screen's 40", row, w)
			}
		}
		joined := strings.ReplaceAll(strings.Join(rows, ""), "│", "")

		return rows, strings.Join(strings.Fields(joined), "")
	}
	const typed = ">alphabravocharliedeltaechofoxtrot"
	rows, text := prompt()
	if !strings.Contains(text, typed) {
		t.Fatalf("prompt = %q, want all that was typed", rows)
	}
	width, view := m.input.Width(), m.input.View()

	m.handleKey(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if !m.log.scrolled {
		t.Fatal("pgup did not scroll")
	}
	rows, text = prompt()
	if !strings.Contains(text, typed) || !strings.Contains(rows[len(rows)-1], "↓") {
		t.Fatalf("scrolled prompt = %q, want all that was typed and the arrow", rows)
	}
	if m.input.Width() != width || m.input.View() != view {
		t.Fatalf("scrolling reflowed the prompt from width %d to %d", width, m.input.Width())
	}

	for range 10 {
		m.handleKey(tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	if rows, text = prompt(); m.log.scrolled || !strings.Contains(text, typed) || strings.Contains(rows[len(rows)-1], "↓") {
		t.Fatalf("followed prompt = %q, want all that was typed and no arrow", rows)
	}
	if m.input.Width() != width {
		t.Fatalf("following the end changed the prompt's width from %d to %d", width, m.input.Width())
	}
}
