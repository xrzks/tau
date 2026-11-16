package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Scratch directories outlive their session, so a file the answer pointed at is
// still there afterwards; they are pruned once they have not been touched for
// scratchMaxAge, and an empty one once it is scratchEmptyAge old.
const (
	scratchMaxAge   = 30 * 24 * time.Hour
	scratchEmptyAge = time.Hour
	// snapshotMaxAge is how long a snapshot repository no session holds is
	// kept: long enough that a crashed session's turn can still be looked at.
	snapshotMaxAge = 24 * time.Hour
)

// lockSuffix names a session's lock file, next to its snapshot repository.
const lockSuffix = ".lock"

// errSessionInUse is a session another tau process is running.
var errSessionInUse = errors.New("the session is open in another tau")

// sessionLock holds a session for the life of the process, so another tau
// neither prunes its snapshots and scratch nor continues it at the same time:
// two processes on one session would share its transcript and its snapshot
// repository, and the first to exit would delete the other's snapshots.
type sessionLock struct {
	f    *os.File
	path string
}

// lockSession takes the lock of session id under root, or reports
// errSessionInUse when another process holds it.
func lockSession(root, id string) (*sessionLock, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(root, id+lockSuffix)
	f, err := tryLock(path, true)
	if err != nil {
		return nil, err
	}

	return &sessionLock{f: f, path: path}, nil
}

// release drops the lock and its file: the session is over.
func (l *sessionLock) release() {
	if l == nil {
		return
	}
	// The file goes first, while it is still held, so no other process takes a
	// lock on a file that is about to disappear.
	_ = os.Remove(l.path)
	_ = l.f.Close()
}

// tryLock takes an exclusive lock on the file at path without waiting, creating
// the file when create is set. It reports errSessionInUse when another process
// holds the lock, and os.ErrNotExist when there is no file and create is not
// set.
func tryLock(path string, create bool) (*os.File, error) {
	flags := os.O_RDWR
	if create {
		flags |= os.O_CREATE
	}
	for {
		// Go opens files close-on-exec, so a command tau runs does not inherit
		// the lock and hold the session after tau exits.
		f, err := os.OpenFile(path, flags, 0o600)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, errSessionInUse
			}
			return nil, err
		}
		// A pruner may have removed the file between the open and the lock,
		// and a lock on a removed file guards nothing: open it again.
		held, err := f.Stat()
		if err == nil {
			if now, statErr := os.Stat(path); statErr == nil && os.SameFile(held, now) {
				return f, nil
			}
		}
		_ = f.Close()
		if !create {
			return nil, os.ErrNotExist
		}
	}
}

// pruneScratch removes the scratch directories that have outlived their use,
// keeping the current session's and those of sessions running elsewhere, whose
// locks are under locks. It is best effort: a directory that cannot be read or
// removed stays for the next launch to try.
func pruneScratch(root, locks, keep string, now time.Time) {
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
		if age <= scratchMaxAge && (age <= scratchEmptyAge || !isEmptyDir(dir)) {
			continue
		}
		// A running session recreates its scratch on demand, but a hidden
		// launch directory runs tau inside it, and that must not vanish.
		lock, err := tryLock(filepath.Join(locks, e.Name()+lockSuffix), false)
		switch {
		case errors.Is(err, os.ErrNotExist):
			_ = os.RemoveAll(dir)
		case err == nil:
			_ = os.RemoveAll(dir)
			_ = lock.Close()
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

// pruneSnapshots removes the snapshot repositories a session left behind when
// it did not end cleanly. A session that is still running holds its lock, and
// its repository stays however long it has been idle; tau left open overnight
// can still revert yesterday's turn.
func pruneSnapshots(root string, now time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		path := filepath.Join(root, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(latestChange(path, info.ModTime())) <= snapshotMaxAge {
			continue
		}
		lockPath := path + lockSuffix
		if !e.IsDir() {
			// A lock whose session crashed before it recorded anything.
			name, ok := strings.CutSuffix(path, lockSuffix)
			if _, err := os.Stat(name); !ok || err == nil {
				continue
			}
			lockPath = path
		}
		lock, err := tryLock(lockPath, true)
		if err != nil {
			continue
		}
		if e.IsDir() {
			_ = os.RemoveAll(path)
		}
		(&sessionLock{f: lock, path: lockPath}).release()
	}
}

func isEmptyDir(dir string) bool {
	entries, err := os.ReadDir(dir)

	return err == nil && len(entries) == 0
}
