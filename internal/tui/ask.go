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

// askMsg carries one form from the run goroutine to the model.
type askMsg struct {
	questions []tool.Question
	reply     chan askReply
}

// askReply is the form's outcome: the answer block, or the reason it ended.
type askReply struct {
	text string
	err  error
}

// asker returns the function the ask tool calls.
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

// askPane shows the ask tool's question form in place of the prompt.
type askPane struct {
	open      bool
	form      *huh.Form
	answers   *askAnswers
	questions []tool.Question
	reply     chan askReply
}

// start builds the form at the size it draws in and holds the reply channel it
// will answer on.
func (p *askPane) start(msg askMsg, width, height int) *huh.Form {
	p.open = true
	p.questions = msg.questions
	p.reply = msg.reply
	p.answers = newAskAnswers(msg.questions, width)

	groups := make([]*huh.Group, 0, 2*len(msg.questions))
	for i, q := range msg.questions {
		field := p.answers.field(i, q)
		groups = append(groups, huh.NewGroup(field))
		if q.AllowOther {
			groups = append(groups, p.answers.otherGroup(i, q))
		}
		if q.Type == "single" || q.Type == "multi" {
			p.answers.lists[i] = field
		}
	}

	p.form = huh.NewForm(groups...).
		WithTheme(askTheme).
		WithShowHelp(false).
		WithKeyMap(askKeyMap()).
		WithWidth(width)
	p.resize(width, height)

	return p.form
}

// resize lays the form out for the terminal it draws in.
func (p *askPane) resize(width, height int) {
	p.form = p.form.WithWidth(width)
	p.answers.fit(width)
	p.form.Update(tea.WindowSizeMsg{Width: width, Height: height})
}

// update feeds one message to the form and reports the outcome once huh says the
// form is done.
func (p *askPane) update(msg tea.Msg, width, height int) (tea.Cmd, *askReply) {
	form, cmd := p.form.Update(msg)
	if f, ok := form.(*huh.Form); ok {
		p.form = f
	}
	// The page may have changed, and a filtered list has a different height.
	p.resize(width, height)

	switch p.form.State {
	case huh.StateCompleted:
		return cmd, &askReply{text: p.answerText()}
	case huh.StateAborted:
		return cmd, &askReply{err: tool.ErrDismissed}
	}

	return cmd, nil
}

// finish answers the waiting run and drops the form.
func (p *askPane) finish(reply askReply) {
	if p.reply != nil {
		p.reply <- reply
	}
	p.clear()
}

// clear drops the form and everything bound to it.
func (p *askPane) clear() {
	p.open = false
	p.form = nil
	p.answers = nil
	p.questions = nil
	p.reply = nil
}

// askAnswers binds the form's fields.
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

// startAsk builds the form and takes over the live region. What the model said
// before asking is printed first, so the form reads in context.
func (m *model) startAsk(msg askMsg) tea.Cmd {
	m.flushAnswer()
	msg.questions = printableQuestions(msg.questions)

	return m.ask.start(msg, m.askWidth(), m.height).Init()
}

// printableQuestions are the model's questions without control characters,
// which the form would draw as they are. The model reads back the cleaned
// options, which it can still recognise.
func printableQuestions(questions []tool.Question) []tool.Question {
	out := make([]tool.Question, len(questions))
	for i, q := range questions {
		q.Question = printable(q.Question)
		q.Description = printable(q.Description)
		q.Default = printable(q.Default)
		if q.Options != nil {
			options := make([]string, len(q.Options))
			for j, o := range q.Options {
				options[j] = printable(o)
			}
			q.Options = options
		}
		out[i] = q
	}

	return out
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

// askWidth is the width the form may draw in.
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

// fieldHeight is the height that shows a list whole.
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

// otherGroup is the page that takes the free text behind Other….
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

// askKey routes one key.
func (m *model) askKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		// The form belongs to the run, so interrupting the run closes it.
		m.run.interrupt()
		return nil
	case "esc":
		m.finishAsk(askReply{err: tool.ErrDismissed})
		return nil
	}

	return m.updateAsk(msg)
}

// updateAsk feeds one message to the form and finishes it when huh reports an
// outcome.
func (m *model) updateAsk(msg tea.Msg) tea.Cmd {
	cmd, reply := m.ask.update(msg, m.askWidth(), m.height)
	if reply != nil {
		m.finishAsk(*reply)
	}

	return cmd
}

// finishAsk prints the answers into the scrollback, hands the outcome back to
// the run goroutine and gives the live region back to the status line.
func (m *model) finishAsk(reply askReply) {
	if reply.err == nil {
		for i, q := range m.ask.questions {
			if answer := m.ask.answers.answer(i, q); answer != "" {
				m.print(styleNoteMark.Render("? ") + styleNoteText.Render(q.Question+" → "+answer))
			}
		}
	}
	m.ask.finish(reply)
}

// answerText is the block the model reads: one line per question, nothing to
// parse.
func (p *askPane) answerText() string {
	var b strings.Builder
	for i, q := range p.questions {
		answer := p.answers.answer(i, q)
		if answer == "" {
			continue
		}
		_, _ = fmt.Fprintf(&b, "- %s: %s\n", q.ID, answer)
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

// progress names the page being answered, which is what a multi-page form
// otherwise leaves the reader guessing at.
func (p *askPane) progress() string {
	if p.form == nil {
		return ""
	}
	field := p.form.GetFocusedField()
	if field == nil {
		return ""
	}
	key := strings.TrimSuffix(field.GetKey(), ".other")
	for i, q := range p.questions {
		if q.ID == key {
			return fmt.Sprintf("Question %d of %d", i+1, len(p.questions))
		}
	}

	return ""
}

// label is the line that opens the form.
func (p *askPane) label() string {
	label := styleAskLabel.Render("Questions")
	if progress := p.progress(); progress != "" {
		label += styleIndicator.Render(" · " + progress)
	}

	return label
}

// view is the form as the live region draws it.
func (p *askPane) view() string {
	return p.label() + "\n" + p.form.View()
}

// askKeyMap is huh's map with Quit taken off ctrl+c: in tau ctrl+c cancels the
// run, which is also what closes the form.
func askKeyMap() *huh.KeyMap {
	km := huh.NewDefaultKeyMap()
	km.Quit = key.NewBinding(key.WithDisabled())

	return km
}
