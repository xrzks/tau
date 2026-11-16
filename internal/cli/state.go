package cli

import (
	"os"
	"path/filepath"
	"time"
)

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

// pruneSnapshots removes the snapshot repositories a session left behind when
// it did not end cleanly. A live session's repository is written every turn, so
// one untouched for a day has no session left.
func pruneSnapshots(root string, now time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(latestChange(dir, info.ModTime())) > 24*time.Hour {
			_ = os.RemoveAll(dir)
		}
	}
}

func isEmptyDir(dir string) bool {
	entries, err := os.ReadDir(dir)

	return err == nil && len(entries) == 0
}
