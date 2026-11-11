package tool

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Reads records the state each file was in when read last returned it, so write
// and edit can refuse to clobber a file the model never saw or one that changed
// after it looked, such as one the user saved in an editor meanwhile. A nil
// Reads records nothing and refuses nothing.
type Reads struct {
	mu     sync.Mutex
	stamps map[string]stamp
}

// stamp is what identifies one version of a file without hashing it.
type stamp struct {
	mod  time.Time
	size int64
}

// NewReads returns an empty record.
func NewReads() *Reads {
	return &Reads{stamps: make(map[string]stamp)}
}

// record notes the version of path the model has now seen, either because read
// returned it or because write or edit produced it.
func (r *Reads) record(path string, info os.FileInfo) {
	if r == nil || info == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stamps[readsKey(path)] = stamp{mod: info.ModTime(), size: info.Size()}
}

// recordPath is record for a file just written, whose info the caller lacks.
func (r *Reads) recordPath(path string) {
	if r == nil {
		return
	}
	if info, err := os.Stat(path); err == nil {
		r.record(path, info)
	}
}

// check refuses to overwrite the existing file at path, now described by info,
// when it changed since the model last read it, or, when mustRead is set, when
// the model never read it at all.
func (r *Reads) check(name, path string, info os.FileInfo, mustRead bool) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	s, ok := r.stamps[readsKey(path)]
	r.mu.Unlock()

	switch {
	case !ok && mustRead:
		return fmt.Errorf("%s: %s already exists and has not been read; read it first, or use edit to change part of it", name, path)
	case ok && (!s.mod.Equal(info.ModTime()) || s.size != info.Size()):
		return fmt.Errorf("%s: %s changed since it was last read (now modified %s); read it again so its new content is not lost",
			name, path, info.ModTime().Format("15:04:05"))
	}

	return nil
}

// readsKey names a file the same way however a call spelled its path.
func readsKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}

	return path
}
