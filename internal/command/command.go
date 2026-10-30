// Package command parses and completes the TUI's slash commands.
package command

import "strings"

// Command is a slash command typed at the start of a prompt. A colon qualifies
// the name, so /skill:plan is the skill command running the plan skill. Args is
// the rest of the line; a command consumes the words it understands and the
// caller sends what is left as the prompt. A slash on a later line is ordinary
// text.
type Command struct {
	Name string
	Sub  string
	Args string
}

// Parse reads one prompt as a command. It reports false for ordinary text,
// including a leading slash that is not alone on its first line.
func Parse(input string) (Command, bool) {
	line := strings.TrimSpace(input)
	if strings.Contains(line, "\n") {
		return Command{}, false
	}
	rest, ok := strings.CutPrefix(line, "/")
	if !ok {
		return Command{}, false
	}

	name, args, _ := strings.Cut(rest, " ")
	name, sub, _ := strings.Cut(name, ":")

	return Command{Name: name, Sub: sub, Args: strings.TrimSpace(args)}, true
}

// Spec is one entry in the slash-command table.
type Spec struct {
	Name string
	Desc string
}

// List is the table the TUI offers and completes. Tests replace it.
var List = []Spec{
	{Name: "new", Desc: "start a new context and clear the transcript"},
	{Name: "compact", Desc: "summarize older messages to free context"},
	{Name: "ro", Desc: "toggle read-only mode, or set it with /ro:on or /ro:off"},
	{Name: "skill", Desc: "list skills, or run one with /skill:<name>"},
}

// Prefix returns what has been typed after the slash while the prompt is still
// a bare command name. A newline, a space or an exact name ends the name: the
// first two mean the prompt is text or has arguments, and the last means the
// user means to run it rather than be offered it back. A colon qualifies the
// name, which is the command's own business to complete.
func Prefix(input string) (string, bool) {
	line := strings.TrimSpace(input)
	if strings.ContainsAny(line, " :\n") {
		return "", false
	}
	prefix, ok := strings.CutPrefix(line, "/")
	if !ok {
		return "", false
	}
	for _, spec := range List {
		if spec.Name == prefix {
			return "", false
		}
	}

	return prefix, true
}

// Match filters names by prefix, keeping the table's order.
func Match(prefix string, list []Spec) []Spec {
	var out []Spec
	for _, spec := range list {
		if strings.HasPrefix(spec.Name, prefix) {
			out = append(out, spec)
		}
	}

	return out
}

// SkillPrefix returns what has been typed after "/skill:" while it is still a
// bare name, so a menu offers skill names the way it offers command names. A
// space ends the name: the rest is the task.
func SkillPrefix(input string) (string, bool) {
	query, ok := strings.CutPrefix(input, "/skill:")
	if !ok || strings.ContainsAny(query, " \n") {
		return "", false
	}

	return query, true
}

// RoPrefix returns what has been typed after "/ro" while it is still a bare
// word, with or without the colon, so the menu can offer the mode that is not
// current as soon as the name is typed.
func RoPrefix(input string) (string, bool) {
	rest, ok := strings.CutPrefix(input, "/ro")
	if !ok || (rest != "" && !strings.HasPrefix(rest, ":")) {
		return "", false
	}
	query := strings.TrimPrefix(rest, ":")
	if strings.ContainsAny(query, " :\n") {
		return "", false
	}

	return query, true
}
