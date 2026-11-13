package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/fsutil"
)

// createStateFile makes dir and opens a new append-only state file in it.
func createStateFile(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	return os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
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
	f := &lazyFile{dir: fsutil.SessionDir(), name: stem + ".jsonl"}

	info.Session = stem
	s := agent.NewSession(f, info)
	// A missing meta line does not make the transcript useless, so a failure
	// here is not fatal either.
	_ = s.RecordMeta(meta)

	return s, func() { _ = f.Close() }
}

// Scratch directories outlive their session, so a file the answer pointed at is
// still there afterwards; they are pruned once they have not been touched for
// scratchMaxAge, and an empty one once it is scratchEmptyAge old.
const (
	scratchMaxAge   = 30 * 24 * time.Hour
	scratchEmptyAge = time.Hour
)

// pruneScratch removes the scratch directories that have outlived their use,
// keeping the current session's. It is best effort: a directory that cannot be
// read or removed stays for the next launch to try.
func pruneScratch(root, keep string, now time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == keep {
			continue
		}
		dir := filepath.Join(root, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		age := now.Sub(latestChange(dir, info.ModTime()))
		if age > scratchMaxAge || (age > scratchEmptyAge && isEmptyDir(dir)) {
			_ = os.RemoveAll(dir)
		}
	}
}

// latestChange is the newest modification time of dir and the entries directly
// in it: writing a file in place does not touch the directory's own time.
func latestChange(dir string, since time.Time) time.Time {
	latest := since
	entries, err := os.ReadDir(dir)
	if err != nil {
		return latest
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}

	return latest
}

func isEmptyDir(dir string) bool {
	entries, err := os.ReadDir(dir)

	return err == nil && len(entries) == 0
}
