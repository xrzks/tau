package cli

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/sandbox"
)

// createStateFile makes dir and opens a new append-only state file in it.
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

// lazyFile opens and locks its transcript on the first write, so a run that
// records no messages leaves no file behind. The lock lasts until Close.
type lazyFile struct {
	dir, name string
	f         *os.File
	err       error
}

func (l *lazyFile) Write(p []byte) (int, error) {
	if l.f == nil && l.err == nil {
		l.f, l.err = createStateFile(l.dir, l.name)
		if l.err == nil {
			l.err = lockSession(l.f)
			if l.err != nil {
				_ = l.f.Close()
				l.f = nil
			}
		}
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
// first record.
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

// stateDir returns tau's state directory, the same one the sandbox mounts.
func stateDir() string {
	return sandbox.StateDir()
}
