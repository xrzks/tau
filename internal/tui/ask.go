package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/xrzks/tau/internal/tool"
)

// askMsg carries one form from the run goroutine to the model. reply is where
// the answer goes back; it is buffered, so a run that is cancelled while the
// form is open leaves nothing blocked.
type askMsg struct {
	questions []tool.Question
	reply     chan askReply
}

// askReply is the form's outcome: the answer block, or the reason it ended.
type askReply struct {
	text string
	err  error
}

// asker returns the function the ask tool calls. It runs on the run goroutine,
// so it only posts to the program and waits.
func asker(prog *tea.Program) tool.Asker {
	return func(ctx context.Context, questions []tool.Question) (string, error) {
		reply := make(chan askReply, 1)
		prog.Send(askMsg{questions: questions, reply: reply})

		select {
		case r := <-reply:
			return r.text, r.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// askVisibleOptions is how many options a long list shows before it scrolls.
const askVisibleOptions = 8

// askAnswers binds the form's fields. The slices are one per question and
// allocated up front, because a field holds a pointer into them. lists holds
// the questions that render as a list, whose height has to be set by hand, and
// width is the width they draw in — what tells a heading how many rows it wraps
// to.
type askAnswers struct {
	single    []string
	multi     [][]string
	text      []string
	confirm   []bool
	other     []string
	questions []tool.Question
	lists     []huh.Field
	width     int
}

func newAskAnswers(questions []tool.Question, width int) *askAnswers {
	n := len(questions)
	return &askAnswers{
		single:    make([]string, n),
		multi:     make([][]string, n),
		text:      make([]string, n),
		confirm:   make([]bool, n),
		other:     make([]string, n),
		questions: questions,
		lists:     make([]huh.Field, n),
		width:     width,
	}
}

// startAsk builds the form and takes over the input area. The run is blocked in
// the tool call while this is open, so the phase is what keeps everything but
// the form from acting on a key.
func (m *model) startAsk(msg askMsg) tea.Cmd {
	m.flushText()
	m.composer.blur()
	m.runPhase = runAsking
	m.askQuestions = msg.questions
	m.askReply = msg.reply

	return m.buildAsk().Init()
}

// buildAsk maps the questions onto one huh form: a page per question, plus the
// free-text page behind an Other… choice.
func (m *model) buildAsk() *huh.Form {
	n := len(m.askQuestions)
	a := newAskAnswers(m.askQuestions, m.askWidth())
	m.ask = a

	groups := make([]*huh.Group, 0, 2*n)
	for i, q := range m.askQuestions {
		field := a.field(i, q)
		groups = append(groups, huh.NewGroup(field))
		if q.AllowOther {
			groups = append(groups, a.otherGroup(i, q))
		}
		if q.Type == "single" || q.Type == "multi" {
			a.lists[i] = field
		}
	}
	m.askGroups = groups

	form := huh.NewForm(groups...).
		WithTheme(askTheme).
		WithShowHelp(false).
		WithKeyMap(askKeyMap()).
		WithWidth(m.askWidth())
	m.askForm = form
	m.fitAsk()

	return form
}

// fitAsk sizes the form to the terminal. huh sizes a form only on a window
// message, which the embedded form never sees, and it draws the pages at their
// unmeasured height until it gets one. List heights are re-applied first,
// because a heading that wraps to more rows at a narrower width takes those
// rows off the list.
func (m *model) fitAsk() {
	m.ask.fit(m.askWidth())
	m.askForm.Update(tea.WindowSizeMsg{Width: m.askWidth(), Height: m.height})
}

// fit sets each list's height for the width it now draws in.
func (a *askAnswers) fit(width int) {
	a.width = width
	for i, f := range a.lists {
		switch f := f.(type) {
		case *huh.Select[string]:
			f.Height(a.fieldHeight(a.questions[i]))
		case *huh.MultiSelect[string]:
			f.Height(a.fieldHeight(a.questions[i]))
		}
	}
}

// askWidth is the width the form may draw in. It is the terminal's, less one
// cell so a full-width row never wraps.
func (m *model) askWidth() int {
	return max(1, m.width-1)
}

// field renders one question as the field its type asks for.
func (a *askAnswers) field(i int, q tool.Question) huh.Field {
	switch q.Type {
	case "single":
		options := huh.NewOptions(q.Options...)
		if q.AllowOther {
			options = append(options, huh.NewOption(tool.AskOtherLabel, tool.AskOtherKey).Selected(false))
		}
		// huh preselects whatever the bound value names, so an empty one has to
		// become the model's default or, failing that, the first option — which
		// is where the cursor would sit anyway.
		a.single[i] = q.Default
		if a.single[i] == "" && len(q.Options) > 0 {
			a.single[i] = q.Options[0]
		}

		return huh.NewSelect[string]().
			Key(q.ID).
			Title(q.Question).
			Description(q.Description).
			Options(options...).
			Value(&a.single[i])

	case "multi":
		options := huh.NewOptions(q.Options...)
		if q.AllowOther {
			options = append(options, huh.NewOption(tool.AskOtherLabel, tool.AskOtherKey).Selected(false))
		}

		return huh.NewMultiSelect[string]().
			Key(q.ID).
			Title(q.Question).
			Description(q.Description).
			Options(options...).
			Value(&a.multi[i])

	case "text":
		field := huh.NewText().
			Key(q.ID).
			Title(q.Question).
			Description(q.Description).
			Lines(3).
			CharLimit(4000)
		if q.Required {
			field = field.Validate(func(s string) error {
				if strings.TrimSpace(s) == "" {
					return fmt.Errorf("an answer is required")
				}

				return nil
			})
		}

		return field.Value(&a.text[i])

	default: // confirm
		// huh centres the buttons by default, which leaves them floating away
		// from the title they answer.
		return huh.NewConfirm().
			Key(q.ID).
			Title(q.Question).
			Description(q.Description).
			WithButtonAlignment(lipgloss.Left).
			Value(&a.confirm[i])
	}
}

// fieldHeight is the height that shows a list whole. huh sizes a list's
// viewport from the options alone and then takes the title and the description
// off that, so a field left to size itself hides one option for every row its
// heading takes. Long lists stop at askVisibleOptions and scroll.
func (a *askAnswers) fieldHeight(q tool.Question) int {
	options := len(q.Options)
	if q.AllowOther {
		options++ // the Other… choice is an option too
	}

	return a.headingLines(q.Question) + a.headingLines(q.Description) + min(options, askVisibleOptions)
}

// headingLines is how many rows a title or description takes once wrapped to
// the field's width.
func (a *askAnswers) headingLines(s string) int {
	if s == "" {
		return 0
	}

	return lipgloss.Height(lipgloss.NewStyle().Width(a.width).Render(s))
}

// otherGroup is the page that takes the free text behind Other…. It is hidden
// until that choice is made, and hidden again if the user goes back and picks
// something else.
func (a *askAnswers) otherGroup(i int, q tool.Question) *huh.Group {
	return huh.NewGroup(
		huh.NewInput().
			Key(q.ID + ".other").
			Title("Other — " + q.Question).
			Value(&a.other[i]).
			Validate(func(s string) error {
				if strings.TrimSpace(s) == "" {
					return fmt.Errorf("an answer is required")
				}

				return nil
			}),
	).WithHideFunc(func() bool { return !a.askedOther(i, q) })
}

// askedOther reports whether the Other… choice is part of the answer so far.
func (a *askAnswers) askedOther(i int, q tool.Question) bool {
	if !q.AllowOther {
		return false
	}
	if q.Type == "multi" {
		return contains(a.multi[i], tool.AskOtherKey)
	}

	return a.single[i] == tool.AskOtherKey
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}

	return false
}

// askKey routes one key. ctrl+c keeps its session meaning — it cancels the run,
// which is what ends the wait — and esc dismisses the questions so the model
// gets a refusal rather than a dead run.
func (m *model) askKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return m.ctrlCKey()
	case "esc":
		m.finishAsk("", tool.ErrDismissed)
		return nil
	}

	return m.updateAsk(msg)
}

// updateAsk feeds one message to the form and finishes it when huh reports an
// outcome. Every message has to reach the form: its own next/submit messages
// arrive that way, and a dropped one leaves the form one key short of done.
func (m *model) updateAsk(msg tea.Msg) tea.Cmd {
	form, cmd := m.askForm.Update(msg)
	if f, ok := form.(*huh.Form); ok {
		m.askForm = f
	}

	// The page may have changed, and a filtered list has a different height.
	m.fitAsk()

	switch m.askForm.State {
	case huh.StateCompleted:
		m.finishAsk(m.answerText(), nil)
	case huh.StateAborted:
		m.finishAsk("", tool.ErrDismissed)
	}

	return cmd
}

// finishAsk hands the outcome back to the run goroutine and gives the input
// area back. It is the one place a form ends, so the reply is sent once.
func (m *model) finishAsk(text string, err error) {
	if m.askReply != nil {
		m.askReply <- askReply{text: text, err: err}
	}
	m.clearAsk()
	if m.quitting {
		m.composer.blur()
	} else {
		m.composer.focus()
	}
}

// clearAsk drops the form. A run that ended on its own — cancelled, or failed —
// never sees a finish, so completeRun clears here too.
func (m *model) clearAsk() {
	m.askForm = nil
	m.askGroups = nil
	m.ask = nil
	m.askReply = nil
	m.askQuestions = nil
}

// answerText is the block the model reads: one line per question, nothing to
// parse. Unanswered optional questions are left out.
func (m *model) answerText() string {
	var b strings.Builder
	for i, q := range m.askQuestions {
		answer := m.ask.answer(i, q)
		if answer == "" {
			continue
		}
		fmt.Fprintf(&b, "- %s: %s\n", q.ID, answer)
	}

	return strings.TrimRight(b.String(), "\n")
}

// answer renders one question's answer, folding in the free text behind Other…
// so the model never sees the sentinel.
func (a *askAnswers) answer(i int, q tool.Question) string {
	switch q.Type {
	case "single":
		if a.single[i] == "" {
			return ""
		}
		if a.single[i] == tool.AskOtherKey {
			return otherText(a.other[i])
		}

		return a.single[i]

	case "multi":
		values := make([]string, 0, len(a.multi[i]))
		for _, v := range a.multi[i] {
			if v == tool.AskOtherKey {
				v = otherText(a.other[i])
			}
			values = append(values, v)
		}

		return strings.Join(values, ", ")

	case "text":
		// Continuation lines are indented so a multi-line answer still reads as
		// one bullet.
		text := strings.TrimSpace(a.text[i])
		return strings.ReplaceAll(text, "\n", "\n  ")

	default: // confirm
		if a.confirm[i] {
			return "yes"
		}

		return "no"
	}
}

// otherText is what the user typed after choosing Other…, or a marker when they
// left it blank.
func otherText(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return "(other, no text given)"
	}

	return s
}

// askProgress names the page being answered, which is what a multi-page form
// otherwise leaves the reader guessing at. The focused field's key names the
// question; the Other… page shares its question's index.
func (m *model) askProgress() string {
	if m.askForm == nil {
		return ""
	}
	field := m.askForm.GetFocusedField()
	if field == nil {
		return ""
	}
	key := strings.TrimSuffix(field.GetKey(), ".other")
	for i, q := range m.askQuestions {
		if q.ID == key {
			return fmt.Sprintf("Question %d of %d", i+1, len(m.askQuestions))
		}
	}

	return ""
}

// askLabel is the rule label that opens the form. The run is waiting rather
// than working, so the spinner gives way to the mode's name and, on a form of
// more than one page, where the reader is in it.
func (m *model) askLabel() string {
	label := styleAskLabel.Render("Questions")
	if p := m.askProgress(); p != "" {
		label += styleIndicator.Render(" · " + p)
	}

	return label
}

// askKeyMap is huh's map with Quit taken off ctrl+c: in tau ctrl+c cancels the
// run, which is also what closes the form. esc stays unbound so it can mean
// "dismiss the questions".
func askKeyMap() *huh.KeyMap {
	km := huh.NewDefaultKeyMap()
	km.Quit = key.NewBinding(key.WithDisabled())

	return km
}
