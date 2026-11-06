package sandbox

import (
	"fmt"
	"strings"
)

// devices are the few device nodes a shell and a terminal program open for
// writing.
var devices = []string{
	"/dev/null", "/dev/zero", "/dev/tty", "/dev/dtracehelper",
}

// profile renders the Seatbelt profile. It guards against accidental writes and
// nothing else: reads, the network, processes and the environment are the
// host's. Seatbelt lets the last matching rule win, which is how a protected
// file inside a writable directory stays protected.
func (p *launch) profile() string {
	var b strings.Builder
	rule := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	rule("(version 1)")
	rule("(allow default)")
	rule("(deny file-write*)")
	rule("(allow file-write* %s %s %s)",
		subpaths(p.Writable), literals(devices), `(regex #"^/dev/ttys[0-9]+$")`)
	if len(p.Creatable) > 0 {
		rule("(allow file-write-create %s)", literals(p.Creatable))
	}
	if len(p.ReadOnly) > 0 {
		rule("(deny file-write* %s)", subpaths(p.ReadOnly))
	}
	if p.Extra != "" {
		rule("%s", p.Extra)
	}

	return b.String()
}

func subpaths(paths []string) string {
	filters := make([]string, 0, len(paths))
	for _, path := range paths {
		filters = append(filters, fmt.Sprintf("(subpath %s)", quote(path)))
	}

	return strings.Join(filters, " ")
}

func literals(paths []string) string {
	filters := make([]string, 0, len(paths))
	for _, path := range paths {
		filters = append(filters, fmt.Sprintf("(literal %s)", quote(path)))
	}

	return strings.Join(filters, " ")
}

// quote renders a profile string literal.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
