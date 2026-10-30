package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/xrzks/tau/internal/core"
)

const (
	// maxAskQuestions bounds one form. A form is a blocking wait on a person,
	// so it stays short enough to read on one screen.
	maxAskQuestions = 6
	// maxAskOptions bounds the choices one question offers.
	maxAskOptions = 10
	// AskOtherKey is the value behind the Other… choice. The model supplies
	// plain strings, so a NUL cannot collide with one.
	AskOtherKey = "\x00other"
	// AskOtherLabel is how the Other… choice reads on screen.
	AskOtherLabel = "Other…"
)

// Question is one thing to ask the user. Type is "single", "multi", "text" or
// "confirm"; Options are the choices for the first two, and AllowOther appends a
// choice that takes a free-text answer instead.
type Question struct {
	ID          string   `json:"id,omitempty"`
	Question    string   `json:"question"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type"`
	Options     []string `json:"options,omitempty"`
	Default     string   `json:"default,omitempty"`
	Required    bool     `json:"required,omitempty"`
	AllowOther  bool     `json:"allow_other,omitempty"`
}

// Asker puts one form to the user and blocks until they submit or the context
// is cancelled. It returns the answer block the model reads, one line per
// question. A nil Asker withholds the tool: nobody would see the question.
type Asker func(ctx context.Context, questions []Question) (string, error)

// ErrDismissed is what an Asker returns when the user closed the form without
// answering. The run continues: the model gets an error result and decides.
var ErrDismissed = errors.New("ask: the user dismissed the questions without answering")

// Ask puts questions to the user and returns the answers. It is the one tool
// whose call waits on a person, so it is unbounded: the per-call timeout would
// hang up on a user who is still reading.
type Ask struct{ ask Asker }

// Name implements Tool.
func (Ask) Name() string { return "ask" }

// Offered implements gated.
func (a Ask) Offered() bool { return a.ask != nil }

// Unbounded implements unbounded: the agent does not time this call out.
func (Ask) Unbounded() bool { return true }

// Schema implements Tool.
func (Ask) Schema() core.Schema {
	return core.Schema{
		Name:        "ask",
		Description: "Ask the user a question when a decision cannot be answered by looking — scope, a destructive choice, a missing credential. Blocks until they answer. Several questions are shown as one form; prefer one call with all of them over several calls.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "questions": {
      "type": "array",
      "description": "One to six questions, one line each.",
      "minItems": 1,
      "maxItems": 6,
      "items": {
        "type": "object",
        "properties": {
          "id": {"type": "string", "description": "Answer key, unique within the call. Defaults to q1..qN."},
          "question": {"type": "string", "description": "The question, one sentence."},
          "type": {"type": "string", "enum": ["single", "multi", "text", "confirm"], "description": "single: pick one option. multi: pick any number. text: free text. confirm: yes or no."},
          "options": {"type": "array", "items": {"type": "string"}, "description": "The choices for single and multi, 2 to 10, likely answer first."},
          "description": {"type": "string", "description": "Optional second line of context under the question."},
          "default": {"type": "string", "description": "For single: the option preselected. Without it the first option is preselected."},
          "required": {"type": "boolean", "description": "For text: the answer must not be empty. Default false."},
          "allow_other": {"type": "boolean", "description": "For single and multi: add an Other… choice that takes free text. Default false."}
        },
        "required": ["question", "type"]
      }
    }
  },
  "required": ["questions"]
}`),
	}
}

// askArgs is the tool's argument shape: one form.
type askArgs struct {
	Questions []Question `json:"questions"`
}

// Run implements Tool.
func (a Ask) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if a.ask == nil {
		return "", errors.New("ask: no user is available to answer")
	}

	qs, err := parseQuestions(args)
	if err != nil {
		return "", err
	}

	text, err := a.ask(ctx, qs)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("ask: the user gave no answer")
	}

	return text, nil
}

// parseQuestions decodes the form and checks what a front end cannot: the
// questions are well formed, the ids are unique, and the types are ones an
// asker knows how to render.
func parseQuestions(args json.RawMessage) ([]Question, error) {
	a, err := decode[askArgs]("ask", args)
	if err != nil {
		return nil, err
	}
	if len(a.Questions) == 0 {
		return nil, required("ask", "questions")
	}
	if len(a.Questions) > maxAskQuestions {
		return nil, fmt.Errorf("ask: at most %d questions, got %d", maxAskQuestions, len(a.Questions))
	}

	seen := make(map[string]bool, len(a.Questions))
	for i := range a.Questions {
		q := &a.Questions[i]
		q.Question = strings.TrimSpace(q.Question)
		if q.Question == "" {
			return nil, required("ask", fmt.Sprintf("questions[%d].question", i))
		}
		if q.ID == "" {
			q.ID = fmt.Sprintf("q%d", i+1)
		}
		if seen[q.ID] {
			return nil, fmt.Errorf("ask: duplicate id %q", q.ID)
		}
		seen[q.ID] = true

		switch q.Type {
		case "single", "multi":
			q.Options = cleanOptions(q.Options)
			if len(q.Options) < 2 {
				return nil, fmt.Errorf("ask: %s needs at least 2 options", q.ID)
			}
			if len(q.Options) > maxAskOptions {
				return nil, fmt.Errorf("ask: %s has %d options, at most %d", q.ID, len(q.Options), maxAskOptions)
			}
		case "text", "confirm":
			q.Options = nil
		default:
			return nil, fmt.Errorf("ask: %s has unknown type %q", q.ID, q.Type)
		}
	}

	return a.Questions, nil
}

// cleanOptions drops blank choices and trims the rest, keeping the model's
// order: the first option is the one preselected.
func cleanOptions(options []string) []string {
	out := make([]string, 0, len(options))
	for _, o := range options {
		if o = strings.TrimSpace(o); o != "" {
			out = append(out, o)
		}
	}

	return out
}
