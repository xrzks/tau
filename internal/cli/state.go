package cli

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/xrzks/tau/internal/agent"
)

// createStateFile makes dir and opens a new append-only state file in it. Both
// callers treat the file as best effort, so a failure is returned, not fatal.
func createStateFile(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	return os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func openLog(enabled bool) (*log.Logger, *os.File) {
	if !enabled {
		return nil, nil
	}
	f, err := createStateFile(logDir(), time.Now().Format("20060102T150405.000")+".log")
	if err != nil {
		return nil, nil
	}

	return log.New(f, "", log.LstdFlags), f
}

// logDir returns the directory holding debug logs.
func logDir() string {
	return filepath.Join(stateDir(), "logs")
}

// sessionDir returns the directory holding session transcripts.
func sessionDir() string {
	return filepath.Join(stateDir(), "sessions")
}

// lazyFile opens its state file on the first write, so a run that records no
// messages leaves no file behind. Close is safe on a file that never opened.
type lazyFile struct {
	dir, name string
	f         *os.File
	err       error
}

func (l *lazyFile) Write(p []byte) (int, error) {
	if l.f == nil && l.err == nil {
		l.f, l.err = createStateFile(l.dir, l.name)
	}
	if l.err != nil {
		return 0, l.err
	}

	return l.f.Write(p)
}

func (l *lazyFile) Close() error {
	if l.f == nil {
		return nil
	}

	return l.f.Close()
}

// openSession starts the JSONL transcript for this process, staging meta as its
// first record. It mirrors openLog: a failure to create the file is not fatal,
// and the run continues without a transcript. Nothing is written until the
// first message arrives, so an idle run leaves no file. The close function is
// always safe to call.
func openSession(info agent.Info, meta agent.Meta) (*agent.Session, func()) {
	// The timestamp orders sessions; the pid keeps two processes started in
	// the same instant out of one file.
	stem := fmt.Sprintf("%s-%d", time.Now().Format("20060102T150405.000"), os.Getpid())
	f := &lazyFile{dir: sessionDir(), name: stem + ".jsonl"}

	info.Session = stem
	s := agent.NewSession(f, info)
	// A missing meta line does not make the transcript useless, so a failure
	// here is not fatal either.
	_ = s.RecordMeta(meta)

	return s, func() { _ = f.Close() }
}

// stateDir returns tau's state directory, honouring XDG_STATE_HOME.
func stateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "tau")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}

	return filepath.Join(home, ".local", "state", "tau")
}
