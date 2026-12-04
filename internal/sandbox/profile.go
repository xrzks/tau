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

// profile renders the Seatbelt profile. It guards against accidental writes and,
// under --no-cwd, against reading the launch directory: the rest of the
// filesystem, the network, processes and the environment are the host's. In a
// writable launch directory, tau may commit, but what git runs or follows when
// the user runs it outside the sandbox stays closed: the .git entry itself, so
// it cannot be swapped for a pointer elsewhere, and the config, hooks and
// commondir inside, of submodules and worktrees too. .env files stay closed as
// well: they hold secrets no snapshot keeps.
// Seatbelt lets the last matching rule win, which is how a cache inside a hidden
// directory stays readable.
func (p *launch) profile() string {
	var b strings.Builder
	rule := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	rule("(version 1)")
	rule("(allow default)")
	rule("(deny file-write*)")
	rule("(allow file-write* %s %s %s)",
		subpaths(p.Writable), literals(devices), `(regex #"^/dev/ttys[0-9]+$")`)
	// The next launch resolves these paths again, outside the profile. A
	// writable root removed and put back as a link, or a missing parent
	// created as one, would point that launch's writes wherever the link
	// does: at $HOME, or at a directory on PATH. So the roots stay where they
	// are, and the parents can only be made as directories.
	rule("(deny file-write-unlink %s)", literals(p.Writable))
	rule("(deny file-write-create (require-all (vnode-type SYMLINK) (require-any %s)))", literals(p.Writable))
	if len(p.Creatable) > 0 {
		rule("(allow file-write-create (require-all (vnode-type DIRECTORY) (require-any %s)))", literals(p.Creatable))
	}
	if p.Project != "" {
		root := regexQuote(p.Project)
		rule("(deny file-write* (regex %s) (regex %s) (regex %s))",
			quote("^"+root+`/(.*/)?\.git$`),
			quote("^"+root+`/(.*/)?\.git/((modules|worktrees)/.*/)?(config[^/]*|commondir|hooks(/.*)?)$`),
			quote("^"+root+`/(.*/)?\.env[^/]*$`))
	}
	if len(p.Hidden) > 0 {
		rule("(deny file-read-data %s)", subpaths(p.Hidden))
	}
	if len(p.Readable) > 0 {
		rule("(allow file-read-data %s)", subpaths(p.Readable))
	}
	// A tmux server started outside the profile keeps running outside it: its
	// panes, windows and run-shell commands are children of a process the
	// profile never covered, so reaching its socket is a write made past the
	// fence. The socket is the only way to ask, so the socket is refused.
	if len(p.Sockets) > 0 {
		rule("(deny network-outbound (remote unix-socket %s))", subpaths(p.Sockets))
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

// regexQuote escapes the characters a profile regex gives a meaning.
func regexQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\.^$|?*+()[]{}`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}

	return b.String()
}

// quote renders a profile string literal.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
