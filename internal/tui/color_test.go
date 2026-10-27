package tui

import (
	"testing"

	"github.com/charmbracelet/colorprofile"
)

// A pty that cannot answer for the user's terminal — taububble's container, an
// ssh hop — makes Bubble Tea's terminfo guess land on ANSI256 while COLORTERM
// still says truecolor. The override must follow COLORTERM, and must not
// override anything when there is nothing better to go on.
func TestColorProfile(t *testing.T) {
	// TTY_FORCE makes Detect treat the (non-tty) test stdout as a terminal, so
	// the env-based half of the decision is exercised.
	base := []string{"TTY_FORCE=1"}

	tests := []struct {
		name string
		env  []string
		want colorprofile.Profile
	}{
		{
			name: "tmux host with truecolor passthrough",
			env:  append(base, "TERM=tmux-256color", "COLORTERM=truecolor"),
			want: colorprofile.TrueColor,
		},
		{
			name: "24bit spelling",
			env:  append(base, "TERM=xterm-256color", "COLORTERM=24bit"),
			want: colorprofile.TrueColor,
		},
		{
			name: "NO_COLOR outranks COLORTERM",
			env:  append(base, "TERM=tmux-256color", "COLORTERM=truecolor", "NO_COLOR=1"),
			want: colorprofile.ASCII,
		},
		{
			name: "dumb terminal is never upgraded",
			env:  append(base, "TERM=dumb", "COLORTERM=truecolor"),
			want: colorprofile.NoTTY,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := colorProfile(tc.env); got != tc.want {
				t.Errorf("profile = %v, want %v", got, tc.want)
			}
		})
	}

	// Without COLORTERM the detected profile stands untouched.
	env := append(base, "TERM=tmux-256color")
	if got, want := colorProfile(env), colorprofile.Detect(nil, env); got != want {
		t.Errorf("without COLORTERM: profile = %v, want %v", got, want)
	}
}
