// Package command parses and completes the TUI's slash commands.
package command

import "strings"

// Command is a slash command typed at the start of a prompt.
type Command struct {
	Name string
	Sub  string
	Args string
}

// Parse reads one prompt as a command.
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
	{Name: "resume", Desc: "list the sessions in this directory"},
}

// Known reports whether name is a command in List.
func Known(name string) bool {
	for _, spec := range List {
		if spec.Name == name {
			return true
		}
	}

	return false
}

// Prefix returns what has been typed after the slash while the prompt is still a
// bare command name.
func Prefix(input string) (string, bool) {
	line := strings.TrimSpace(input)
	if strings.ContainsAny(line, " :\n") {
		return "", false
	}
	prefix, ok := strings.CutPrefix(line, "/")
	if !ok {
		return "", false
	}
	if Known(prefix) {
		return "", false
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

// SkillPrefix returns what has been typed after "/skill:" while it is still a bare
// name, so a menu offers skill names the way it offers command names.
func SkillPrefix(input string) (string, bool) {
	query, ok := strings.CutPrefix(input, "/skill:")
	if !ok || strings.ContainsAny(query, " \n") {
		return "", false
	}

	return query, true
}

// ResumePrefix returns what has been typed after "/resume" while it is a bare
// session id, so the menu offers the sessions the prompt matches.
func ResumePrefix(input string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(input), "/resume")
	if !ok || (rest != "" && !strings.HasPrefix(rest, " ")) {
		return "", false
	}

	return strings.TrimSpace(rest), true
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
