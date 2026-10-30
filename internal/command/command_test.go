package command

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		input string
		want  Command
		ok    bool
	}{
		{"/new", Command{Name: "new"}, true},
		{"  /new  ", Command{Name: "new"}, true},
		{"/new extra", Command{Name: "new", Args: "extra"}, true},
		{"/skill:review the diff", Command{Name: "skill", Sub: "review", Args: "the diff"}, true},
		{"/skill:review", Command{Name: "skill", Sub: "review"}, true},
		{"/skill review the diff", Command{Name: "skill", Args: "review the diff"}, true},
		{"/ro:off review this", Command{Name: "ro", Sub: "off", Args: "review this"}, true},
		{"/ro:", Command{Name: "ro", Sub: ""}, true},
		{"hello", Command{}, false},
		{"say /new", Command{}, false},
		{"", Command{}, false},
		// A leading slash in a multi-line prompt is text, not a command.
		{"/new\nthen explain", Command{}, false},
	}

	for _, tc := range cases {
		got, ok := Parse(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v, %v", tc.input, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPrefix(t *testing.T) {
	cases := []struct {
		input string
		want  string
		ok    bool
	}{
		{"/", "", true},
		{"/n", "n", true},
		{" /ne ", "ne", true},
		{"/new", "", false},       // an exact name runs instead
		{"/new extra", "", false}, // arguments
		{"/new\nmore", "", false}, // multi-line prompt
		{"/skill:rev", "", false}, // a colon qualifies the name
		{"hello", "", false},
		{"", "", false},
	}

	for _, tc := range cases {
		got, ok := Prefix(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("Prefix(%q) = %q, %v; want %q, %v", tc.input, got, ok, tc.want, tc.ok)
		}
	}
}

func TestSkillPrefix(t *testing.T) {
	cases := []struct {
		input string
		want  string
		ok    bool
	}{
		{"/skill:", "", true},
		{"/skill:rev", "rev", true},
		{"/skill:review the diff", "", false}, // a space ends the name
		{"/skill", "", false},
		{"/skills", "", false},
		{"/skill rev", "", false},
		{"/new", "", false},
	}

	for _, tc := range cases {
		got, ok := SkillPrefix(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("SkillPrefix(%q) = %q, %v; want %q, %v", tc.input, got, ok, tc.want, tc.ok)
		}
	}
}

func TestRoPrefix(t *testing.T) {
	cases := []struct {
		input string
		want  string
		ok    bool
	}{
		{"/ro", "", true},
		{"/ro:", "", true},
		{"/ro:o", "o", true},
		{"/ro:on", "on", true},
		{"/ro:on review this", "", false}, // a space ends the word
		{"/ro on", "", false},
		{"/ro:on\nmore", "", false},
		{"/row:", "", false},
		{"/r", "", false},
		{"/skill:", "", false},
	}

	for _, tc := range cases {
		got, ok := RoPrefix(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("RoPrefix(%q) = %q, %v; want %q, %v", tc.input, got, ok, tc.want, tc.ok)
		}
	}
}

func TestMatchKeepsTableOrder(t *testing.T) {
	list := []Spec{{Name: "new"}, {Name: "note"}, {Name: "help"}}

	got := Match("n", list)
	if len(got) != 2 || got[0].Name != "new" || got[1].Name != "note" {
		t.Fatalf("matches = %+v, want new and note", got)
	}
	if got := Match("x", list); len(got) != 0 {
		t.Fatalf("matches = %+v, want none", got)
	}
}

func TestListCoversEveryCommandTheTUIRuns(t *testing.T) {
	have := make(map[string]bool, len(List))
	for _, spec := range List {
		have[spec.Name] = true
		if spec.Desc == "" {
			t.Errorf("command %q has no description", spec.Name)
		}
	}
	for _, name := range []string{"new", "ro", "skill"} {
		if !have[name] {
			t.Errorf("%q is handled by the TUI but missing from List", name)
		}
	}
}
