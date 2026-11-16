// Package change keeps track of what tau changed in the launch directory, so the
// user can keep or revert each file once a turn is over. tau writes the project
// directly; before and after every turn it snapshots the tree into a git
// repository of its own, outside the project, and the files that differ between
// the two snapshots are the turn's changes.
package change

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xrzks/tau/internal/fsutil"
)

// Limits on the snapshots: a tree with more files than maxFiles is not
// snapshotted at all, and a snapshot that takes longer than snapshotTimeout
// fails.
const (
	maxFiles        = 20000
	snapshotTimeout = 30 * time.Second
)

// Change is one file's change since the turn that first changed it.
type Change struct {
	// Path is the file, absolute.
	Path string
	// Old is the content before the turn, New the content on disk now. Existed
	// and Exists report whether there was a file. A symlink's content is its
	// target.
	Old, New        []byte
	Existed, Exists bool
	// Unreadable says why the contents are not shown, such as a binary or
	// oversized file; the change is still listed.
	Unreadable string
}

// Kind is the one-letter status git would give the change.
func (c Change) Kind() string {
	switch {
	case !c.Exists:
		return "D"
	case !c.Existed:
		return "A"
	}

	return "M"
}

// pending is what the Set remembers about one changed file.
type pending struct {
	// base is the snapshot from before the turn that first changed the file.
	base string
	// sum is the file as the last turn left it, so a revert can tell that the
	// user has changed it since.
	sum [sha256.Size]byte
	// change is the change as Get last read it, or nil.
	change *Change
}

// Set is the changes made in one session that the user has not decided on.
type Set struct {
	root   string
	gitDir string

	init    sync.Once
	initErr error

	mu      sync.Mutex
	turn    string
	order   []string
	pending map[string]pending
}

// New returns the set for edits under root, snapshotted into a repository at
// gitDir. The first snapshot starts now, in the background, so the first turn
// does not wait for all of it.
func New(root, gitDir string) *Set {
	s := &Set{root: filepath.Clean(root), gitDir: gitDir, pending: map[string]pending{}}
	go s.init.Do(s.setup)

	return s
}

// Root is the launch directory.
func (s *Set) Root() string { return s.root }

// setup creates the repository and records the tree once, which is the slow
// part: every later snapshot only rehashes what changed.
func (s *Set) setup() {
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	if _, err := os.Stat(filepath.Join(s.gitDir, "HEAD")); err != nil {
		if err := os.MkdirAll(s.gitDir, 0o700); err != nil {
			s.initErr = err
			return
		}
		if _, err := s.git(ctx, "init", "-q"); err != nil {
			s.initErr = err
			return
		}
	}
	// The project's own excludes apply to its snapshots too.
	if data, err := os.ReadFile(filepath.Join(s.root, ".git", "info", "exclude")); err == nil {
		_ = os.MkdirAll(filepath.Join(s.gitDir, "info"), 0o700)
		_ = os.WriteFile(filepath.Join(s.gitDir, "info", "exclude"), data, 0o600)
	}
	out, err := s.git(ctx, "ls-files", "-z", "--others", "--cached", "--exclude-standard")
	if err != nil {
		s.initErr = err
		return
	}
	if n := bytes.Count(out, []byte{0}); n > maxFiles {
		s.initErr = fmt.Errorf("the launch directory has more than %d files", maxFiles)
		return
	}
	if _, err := s.snapshot(ctx); err != nil {
		s.initErr = err
	}
}

// Begin snapshots the tree before a turn. An error means the turn's changes
// cannot be listed or reverted.
func (s *Set) Begin() error {
	s.init.Do(s.setup)
	if s.initErr != nil {
		return fmt.Errorf("changes are not tracked: %w", s.initErr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	commit, err := s.snapshot(ctx)
	if err != nil {
		return fmt.Errorf("changes in this turn are not tracked: %w", err)
	}
	s.mu.Lock()
	s.turn = commit
	s.mu.Unlock()

	return nil
}

// End snapshots the tree after a turn and adds what the turn changed to the
// pending changes. A file whose content is back where it started is no longer
// pending.
func (s *Set) End() error {
	s.mu.Lock()
	start := s.turn
	s.turn = ""
	s.mu.Unlock()
	if start == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	end, err := s.snapshot(ctx)
	if err != nil {
		return fmt.Errorf("changes in this turn are not tracked: %w", err)
	}
	out, err := s.git(ctx, "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", start, end)
	if err != nil {
		return fmt.Errorf("changes in this turn are not tracked: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" {
			continue
		}
		path := filepath.Join(s.root, filepath.FromSlash(rel))
		p, ok := s.pending[path]
		if !ok {
			p.base = start
			s.order = append(s.order, path)
		}
		p.sum = sumDisk(path)
		p.change = nil
		s.pending[path] = p
	}
	for _, path := range append([]string(nil), s.order...) {
		if s.unchanged(ctx, path) {
			s.drop(path)
		}
	}

	return nil
}

// unchanged reports whether path is as it was before the turn that changed it.
func (s *Set) unchanged(ctx context.Context, path string) bool {
	old, existed, err := s.baseContent(ctx, s.pending[path].base, path)
	if err != nil {
		return false
	}
	now, exists := readLink(path)

	return existed == exists && bytes.Equal(old, now)
}

// Pending is every change not decided on yet, in the order the files were
// first changed.
func (s *Set) Pending() []Change {
	s.mu.Lock()
	paths := append([]string(nil), s.order...)
	s.mu.Unlock()

	out := make([]Change, 0, len(paths))
	for _, path := range paths {
		if c, ok := s.Get(path); ok {
			out = append(out, c)
		}
	}

	return out
}

// Get returns path's change: read from the snapshot and the disk the first
// time, and as it was read then until a turn changes the file again.
func (s *Set) Get(path string) (Change, bool) {
	s.mu.Lock()
	p, ok := s.pending[path]
	s.mu.Unlock()
	if !ok {
		return Change{}, false
	}
	if p.change != nil {
		return *p.change, true
	}

	c := Change{Path: path}
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	var err error
	if c.Old, c.Existed, err = s.baseContent(ctx, p.base, path); err != nil {
		c.Unreadable = err.Error()
	}
	c.New, c.Exists = readLink(path)
	for _, data := range [][]byte{c.Old, c.New} {
		switch {
		case len(data) > fsutil.MaxFileBytes:
			c.Unreadable = "too large to show"
		case fsutil.IsBinary(data):
			c.Unreadable = "binary file"
		}
	}
	if c.Unreadable != "" {
		c.Old, c.New = nil, nil
	}
	s.mu.Lock()
	if p, ok := s.pending[path]; ok {
		p.change = &c
		s.pending[path] = p
	}
	s.mu.Unlock()

	return c, true
}

// Len is the number of pending changes.
func (s *Set) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.order)
}

// Keep accepts path's change: it is no longer pending.
func (s *Set) Keep(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.drop(path)
}

// Revert puts path back as it was before the turn that changed it. A file the
// user has changed since that turn is left alone, so their edit is not lost.
func (s *Set) Revert(path string) error {
	s.mu.Lock()
	p, ok := s.pending[path]
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("%s has no pending change", path)
	}
	if sumDisk(path) != p.sum {
		return errors.New("changed after tau's turn, so it is left as it is")
	}

	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	_, existed, err := s.baseContent(ctx, p.base, path)
	if err != nil {
		return err
	}
	if existed {
		_, err = s.git(ctx, "checkout", p.base, "--", s.rel(path))
	} else if err = os.Remove(path); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	s.Keep(path)

	return nil
}

func (s *Set) drop(path string) {
	delete(s.pending, path)
	for i, p := range s.order {
		if p == path {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

// snapshot records the tree as a commit and returns its hash.
func (s *Set) snapshot(ctx context.Context) (string, error) {
	if _, err := s.git(ctx, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := s.git(ctx, "commit", "-q", "--allow-empty", "--no-verify", "-m", "tau"); err != nil {
		return "", err
	}
	out, err := s.git(ctx, "rev-parse", "HEAD")

	return strings.TrimSpace(string(out)), err
}

// baseContent is path's content in a snapshot, and whether it was there.
func (s *Set) baseContent(ctx context.Context, commit, path string) ([]byte, bool, error) {
	out, err := s.git(ctx, "ls-tree", "-z", commit, "--", s.rel(path))
	if err != nil || len(out) == 0 {
		return nil, false, err
	}
	data, err := s.git(ctx, "cat-file", "-p", commit+":"+s.rel(path))

	return data, err == nil, err
}

// rel is path relative to the root, in git's spelling.
func (s *Set) rel(path string) string {
	rel, err := filepath.Rel(s.root, path)
	if err != nil {
		return path
	}

	return filepath.ToSlash(rel)
}

// gitEnv are the variables that would point git somewhere other than the
// snapshot repository.
var gitEnv = []string{"GIT_DIR=", "GIT_WORK_TREE=", "GIT_INDEX_FILE=", "GIT_OBJECT_DIRECTORY=", "GIT_ALTERNATE_OBJECT_DIRECTORIES="}

// git runs one git command on the snapshot repository, with the launch
// directory as its work tree. Nothing in the user's configuration may turn a
// snapshot into something else: no hooks, signing, line-ending rewrites or
// automatic gc.
func (s *Set) git(ctx context.Context, args ...string) ([]byte, error) {
	argv := []string{
		"--git-dir=" + s.gitDir, "--work-tree=" + s.root,
		"-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false", "-c", "core.safecrlf=false",
		"-c", "core.fsmonitor=false", "-c", "commit.gpgsign=false", "-c", "gc.auto=0",
		"-c", "advice.addEmbeddedRepo=false", "-c", "user.name=tau", "-c", "user.email=tau@localhost",
	}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	cmd.Dir = s.root
	cmd.Env = []string{"GIT_LITERAL_PATHSPECS=1"}
	for _, kv := range os.Environ() {
		if !hasAnyPrefix(kv, gitEnv) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", args[0], msg)
	}

	return out, nil
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}

	return false
}

// readLink reads a file as git records it: a symlink's target, or a regular
// file's bytes. A file over the size limit reads as that many zero bytes and
// one more, which is enough to call it too large.
func readLink(path string) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		return []byte(target), err == nil
	}
	if info.Size() > fsutil.MaxFileBytes {
		return make([]byte, fsutil.MaxFileBytes+1), true
	}
	data, err := os.ReadFile(path)

	return data, err == nil
}

// sumDisk fingerprints path as it is now; a missing file has the zero sum.
func sumDisk(path string) [sha256.Size]byte {
	info, err := os.Lstat(path)
	if err != nil {
		return [sha256.Size]byte{}
	}
	if info.Size() > fsutil.MaxFileBytes {
		// Too large to read whole: the size and time stand in for it.
		return sha256.Sum256(fmt.Appendf(nil, "%d %d", info.Size(), info.ModTime().UnixNano()))
	}
	data, _ := readLink(path)

	return sha256.Sum256(append([]byte{1}, data...))
}
