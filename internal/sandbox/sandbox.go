// Package sandbox launches tau under a macOS Seatbelt profile. The process
// stays resident and runs a second copy of itself, confined by sandbox-exec, as
// its child. The prompt and a one-shot answer both use the executable that was
// started; startup never compiles code, builds an image or looks for a
// companion binary.
package sandbox

import (
	"fmt"
	"io"
	"os"
	"runtime"
)

// Launcher flags. They are read before the profile is applied, so they are
// stripped here and never reach tau inside it.
const (
	FlagNoCwd     = "no-cwd"
	FlagNoSandbox = "no-sandbox"
	FlagDryRun    = "dry-run"
)

// NoCwdEnv tells the tau inside the profile that the launch directory, which
// it names, is hidden from it: tau starts elsewhere, so it needs the name to
// find the sessions recorded there, and must neither offer nor mention it.
const NoCwdEnv = "TAU_NO_CWD"

// NoSandboxEnv marks the session of a tau that was started outside tau's own
// boundary, so it can record and announce that. Its value names the reason,
// because the two ways out are not the same promise.
const NoSandboxEnv = "TAU_NO_SANDBOX"

// Reasons carried by NoSandboxEnv.
const (
	// DisabledReason is --no-sandbox: tau has this machine's filesystem.
	DisabledReason = "disabled"
	// ForeignReason is a tau started inside a container or sandbox it did not
	// launch: the boundary in force is that one's, whatever it happens to be.
	ForeignReason = "foreign-container"
)

// Notice is what a session says about the boundary it is running under, or the
// empty string when the boundary is tau's own. It sits beside the reasons so a
// new one cannot reach the user as nothing at all: a value the launcher does not
// write still left the boundary off, and a session silent about it would look
// confined.
func Notice() string {
	reason := os.Getenv(NoSandboxEnv)
	switch reason {
	case "":
		return ""
	case DisabledReason:
		return "sandbox off: tau can read and write anywhere on this machine"
	case ForeignReason:
		return "sandbox off: tau is in a sandbox it did not launch, so its own boundary is not in force"
	}

	return fmt.Sprintf("sandbox off: %s=%q names no boundary tau knows, so it vouches for none", NoSandboxEnv, reason)
}

// SandboxedEnv is set in the sandbox's environment by the launcher, so a tau
// inside it can tell its own boundary from somebody else's.
const SandboxedEnv = "TAU_SANDBOXED"

// Options is one launch request.
type Options struct {
	// NoCwd hides the launch directory's contents from tau.
	NoCwd bool
	// ReadOnly keeps the launch directory read-only: tau's own -ro, which the
	// launcher learns from tau's flags.
	ReadOnly bool
	Disable  bool
	DryRun   bool
	Args     []string // arguments for tau

	// host is the machine this launch was planned for, filled by parse. A test
	// that plans another host sets its own.
	host host
}

// host is what a launch observes about the machine it plans for.
type host struct {
	// goos names the OS the launch targets.
	goos string
	// markers are the files an engine leaves inside its containers.
	markers []string
	// confined reports whether this process already runs under a Seatbelt
	// profile. Nil means it does not.
	confined func() bool
}

// thisHost is the machine this process runs on.
func thisHost() host {
	return host{goos: runtime.GOOS, markers: containerMarkers(), confined: seatbeltConfined}
}

// inside reports whether this process already runs inside a boundary: a
// container, which leaves a marker file, or a Seatbelt profile.
func (h host) inside() bool {
	for _, marker := range h.markers {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}

	return h.confined != nil && h.confined()
}

// describesLaunch reports whether these flags ask for something that only
// happens while entering the sandbox.
func (o Options) describesLaunch() bool {
	return o.NoCwd || o.DryRun
}

// Main runs tau, or launches it inside the sandbox. run executes tau in this
// process and is only called when the boundary is unwanted or already present.
// readOnly reports whether tau's own arguments ask for a read-only session, so
// the profile can keep the launch directory closed.
func Main(args []string, stdout, stderr io.Writer, run func([]string) int, readOnly func([]string) bool) int {
	opts, err := parse(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "tau: %v\n", err)

		return 2
	}
	opts.ReadOnly = readOnly != nil && readOnly(opts.Args)

	return execute(opts, stdout, stderr, run)
}

// execute runs one parsed launch request. It is separate from Main so a test can
// hand it the host it observed itself.
func execute(opts Options, stdout, stderr io.Writer, run func([]string) int) int {
	// Asking for help or the version gets an answer, even where sandbox-exec is
	// unavailable.
	if isHelp(opts.Args) {
		return run(opts.Args)
	}
	inside := opts.host.inside()
	// Nothing is launched from inside a boundary, and --no-sandbox asks for no
	// launch at all, so a flag that describes one has nowhere to apply. Dropping
	// it silently would make a --dry-run print nothing, which looks like a dry
	// run that allowed everything, and a --no-cwd hide nothing.
	if (inside || opts.Disable) && opts.describesLaunch() {
		_, _ = fmt.Fprintln(stderr, "tau: --no-cwd and --dry-run need tau's own sandbox, and this invocation launches none")

		return 2
	}
	if inside {
		// --no-sandbox needs no error here: tau launches no sandbox inside one,
		// which is all that flag asks for. A boundary tau did not launch is not
		// tau's own either, and saying nothing would leave an unconfined
		// session looking confined. An explicit flag still gets to name its own
		// reason: it is what the user asked for, not something tau has to infer.
		switch {
		case os.Getenv(SandboxedEnv) != "":
			// tau's own sandbox is the boundary it vouches for.
		case opts.Disable:
			_ = os.Setenv(NoSandboxEnv, DisabledReason)
		default:
			_ = os.Setenv(NoSandboxEnv, ForeignReason)
		}

		return run(opts.Args)
	}
	if opts.Disable {
		_ = os.Setenv(NoSandboxEnv, DisabledReason)

		return run(opts.Args)
	}
	binary, err := executable()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "tau: %v\n", err)
		return 2
	}
	p, err := newLaunch(opts, binary)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "tau: %v\n", err)
		return 2
	}
	if opts.DryRun {
		_, _ = fmt.Fprintln(stdout, p.command())
		return 0
	}
	if err := p.prepare(); err != nil {
		_, _ = fmt.Fprintf(stderr, "tau: %v\n", err)
		return 2
	}

	return p.run(stdout, stderr)
}

// containerMarkers are the files engines leave behind inside a container:
// Podman writes the first, Docker the second. A file rather than an environment
// variable, because a variable is too easy to leave exported, which would switch
// the boundary off without saying so.
func containerMarkers() []string {
	return []string{"/run/.containerenv", "/.dockerenv"}
}

// parse consumes the launcher flags that precede tau's own.
func parse(args []string) (Options, error) {
	opts := Options{host: thisHost()}
	for len(args) > 0 {
		arg := args[0]
		switch arg {
		case "--" + FlagNoSandbox:
			opts.Disable = true
		case "--" + FlagDryRun:
			opts.DryRun = true
		case "--" + FlagNoCwd:
			opts.NoCwd = true
		default:
			opts.Args = args

			return opts, nil
		}
		args = args[1:]
	}

	return opts, nil
}

func isHelp(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "-h", "-help", "--help", "help", "-v", "--version":
		return true
	}

	return false
}
