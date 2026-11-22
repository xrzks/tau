// Package change keeps track of what tau changed in the launch directory, so the
// user can keep or revert each file once a turn is over. tau writes the project
// directly; before and after every turn it snapshots the tree into a git
// repository of its own, outside the project, and the files that differ between
// the two snapshots are the turn's changes.
package change

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xrzks/tau/internal/fsutil"
)

// Limits on the snapshots: a tree with more files than maxFiles is not
// snapshotted at all, and a snapshot that takes longer than snapshotTimeout
// fails. The first snapshot records the whole tree, so it has longer.
//
// git hashes and compresses about a gigabyte a minute of incompressible data
// such as images, and every session keeps a copy of what it snapshots, so a
// snapshot takes at most maxSnapshotBytes of new files: the largest of them are
// left out until the rest fit.
const (
	maxFiles         = 20000
	maxSnapshotBytes = 256 << 20
	snapshotTimeout  = 30 * time.Second
	setupTimeout     = 2 * time.Minute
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
	// ignored says the file was gitignored when base was taken, so its absence
	// from base does not mean it was absent from the disk.
	ignored bool
	// change is the change as Get last read it, or nil.
	change *Change
}

// Set is the changes made in one session that the user has not decided on.
type Set struct {
	root   string
	gitDir string

	init    sync.Once
	initErr error
	// exclude is what the snapshots leave out besides the gitignored files:
	// the project's own excludes and .env files.
	exclude string

	mu   sync.Mutex
	turn string
	// last is the snapshot the previous turn ended with, so the next can tell
	// what the user changed in between.
	last string
	// ignored are the gitignored paths in the tree when the turn began, as git
	// lists them: a directory that is ignored whole ends in a slash.
	ignored []string
	order   []string
	pending map[string]pending
	// nested are the git repositories inside the tree, which the snapshots
	// leave out, and told how many of them the user has heard about.
	nested []string
	told   int
	// large are the files left out to keep the snapshots within budget, and
	// toldLarge how many of them the user has heard about.
	large     []skipped
	toldLarge int

	// budget and setupTimeout are maxSnapshotBytes and setupTimeout, which a
	// test can lower.
	budget       int64
	setupTimeout time.Duration
}

// skipped is a file the snapshots leave out for its size.
type skipped struct {
	rel  string
	size int64
}

// New returns the set for edits under root, snapshotted into a repository at
// gitDir. The first snapshot starts now, in the background, so the first turn
// does not wait for all of it.
func New(root, gitDir string) *Set {
	s := makeSet(root, gitDir)
	go s.init.Do(s.setup)

	return s
}

func makeSet(root, gitDir string) *Set {
	return &Set{
		root: filepath.Clean(root), gitDir: gitDir, pending: map[string]pending{},
		budget: maxSnapshotBytes, setupTimeout: setupTimeout,
	}
}

// Root is the launch directory.
func (s *Set) Root() string { return s.root }

// setup creates the repository and records the tree once, which is the slow
// part: every later snapshot only rehashes what changed. A repository that
// failed is removed, so a session that cannot track changes does not keep a
// copy of the tree either; nothing else in it serves this process.
func (s *Set) setup() {
	if s.initErr = s.create(); s.initErr != nil {
		_ = os.RemoveAll(s.gitDir)
	}
}

func (s *Set) create() error {
	ctx, cancel := withTimeout(s.setupTimeout)
	defer cancel()
	if _, err := os.Stat(filepath.Join(s.gitDir, "HEAD")); err != nil {
		if err := os.MkdirAll(s.gitDir, 0o700); err != nil {
			return err
		}
		if _, err := s.git(ctx, "init", "-q"); err != nil {
			return err
		}
	}
	// The project's own excludes apply to its snapshots too. .env files, which
	// tau cannot write, are left out so that no snapshot copies a secret; a
	// directory named like one is not.
	s.exclude = ".env*\n!.env*/\n"
	if data, err := os.ReadFile(filepath.Join(s.root, ".git", "info", "exclude")); err == nil {
		s.exclude = string(data) + "\n" + s.exclude
	}
	// A launch directory that holds tau's state, such as ~/.local, would
	// otherwise snapshot the snapshots themselves, and the transcripts with
	// them, and list them as every turn's changes.
	for _, dir := range []string{s.gitDir, fsutil.StateDir()} {
		if rel, ok := below(s.root, dir); ok {
			s.exclude += "/" + escapeGlob(rel) + "/\n"
		}
	}
	if err := s.writeExclude(); err != nil {
		return err
	}
	// The project's .gitattributes may convert line endings, run filters or
	// expand keywords between the disk and a snapshot, so a revert would not
	// write back the bytes that were there. Attributes in the repository's own
	// info/attributes take precedence over every .gitattributes in the tree.
	if err := os.WriteFile(filepath.Join(s.gitDir, "info", "attributes"),
		[]byte("* -text -eol -crlf -filter -ident -working-tree-encoding\n"), 0o600); err != nil {
		return err
	}
	out, err := s.git(ctx, "ls-files", "-z", "--others", "--cached", "--exclude-standard")
	if err != nil {
		return err
	}
	if n := bytes.Count(out, []byte{0}); n > maxFiles {
		return fmt.Errorf("the launch directory has more than %d files", maxFiles)
	}
	_, err = s.snapshot(ctx)

	return err
}

// withTimeout is a context for git commands that says, once it expires, how
// long they had: git killed at the deadline has nothing to say for itself.
func withTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(context.Background(), d, fmt.Errorf("timed out after %s", d))
}

// Begin snapshots the tree before a turn. An error means the turn's changes,
// or some of them, cannot be listed or reverted.
func (s *Set) Begin() error {
	s.init.Do(s.setup)
	if s.initErr != nil {
		return fmt.Errorf("changes are not tracked: %w", s.initErr)
	}
	ctx, cancel := withTimeout(snapshotTimeout)
	defer cancel()
	commit, err := s.snapshot(ctx)
	if err != nil {
		return fmt.Errorf("changes in this turn are not tracked: %w", err)
	}
	// A file the snapshot leaves out because it is ignored still exists. If
	// the turn un-ignores and edits it, it would look new, and a revert would
	// delete it; this list is how the revert knows better.
	out, err := s.git(ctx, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return fmt.Errorf("changes in this turn are not tracked: %w", err)
	}
	s.mu.Lock()
	s.turn = commit
	s.ignored = strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	nested := s.nested[s.told:]
	s.told = len(s.nested)
	large := s.large[s.toldLarge:]
	s.toldLarge = len(s.large)
	s.mu.Unlock()

	var notes []string
	if len(nested) > 0 {
		notes = append(notes, "/changes does not list edits inside nested git repositories: "+strings.Join(nested, ", "))
	}
	if len(large) > 0 {
		notes = append(notes, largeNote(large))
	}
	if len(notes) > 0 {
		return errors.New(strings.Join(notes, "; "))
	}

	return nil
}

// largeNote tells the user which files the snapshots left out for their size,
// naming the largest few.
func largeNote(large []skipped) string {
	var total int64
	for _, f := range large {
		total += f.size
	}
	const named = 3
	var names []string
	for _, f := range large[:min(named, len(large))] {
		names = append(names, f.rel)
	}
	list := strings.Join(names, ", ")
	if len(large) > named {
		list += fmt.Sprintf(" and %d more", len(large)-named)
	}
	files := "files"
	if len(large) == 1 {
		files = "file"
	}

	return fmt.Sprintf("/changes does not track %d large %s (%s), which would make every snapshot slow: %s",
		len(large), files, formatBytes(total), list)
}

func formatBytes(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}

	return fmt.Sprintf("%d MB", max(1, n>>20))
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
	ctx, cancel := withTimeout(snapshotTimeout)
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
	last := s.last
	s.last = end
	s.mu.Unlock()
	// What changed between the last turn's end and this one's start is the
	// user's. A pending file among it no longer reverts to before tau's first
	// turn: that would undo the user's edit along with tau's.
	between := map[string]bool{}
	if last != "" && last != start {
		changed, err := s.git(ctx, "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", last, start)
		if err != nil {
			return fmt.Errorf("changes in this turn are not tracked: %w", err)
		}
		for _, rel := range strings.Split(string(changed), "\x00") {
			between[rel] = true
		}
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
			s.order = append(s.order, path)
		}
		if !ok || between[rel] {
			p.base = start
			p.ignored = s.wasIgnored(rel)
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
	ctx, cancel := withTimeout(snapshotTimeout)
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
	// Putting a file back where a directory now is would take the directory
	// with it, and whatever is in it that no snapshot holds.
	if entries, err := os.ReadDir(path); err == nil && len(entries) > 0 {
		return errors.New("is a directory with files in it now, so it is left as it is")
	}
	if sumDisk(path) != p.sum {
		return errors.New("changed after tau's turn, so it is left as it is")
	}

	ctx, cancel := withTimeout(snapshotTimeout)
	defer cancel()
	existed, _, err := s.blob(ctx, p.base, path)
	if err != nil {
		return err
	}
	if !existed && p.ignored {
		return errors.New("was gitignored before the turn, so tau has no copy of it and leaves it as it is")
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

// wasIgnored reports whether rel was gitignored when the turn began, itself or
// through an ignored directory. The caller holds s.mu.
func (s *Set) wasIgnored(rel string) bool {
	for _, ignored := range s.ignored {
		if ignored == "" {
			continue
		}
		if ignored == rel || strings.HasSuffix(ignored, "/") && strings.HasPrefix(rel, ignored) {
			return true
		}
	}

	return false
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
	if err := s.excludeNew(ctx); err != nil {
		return "", err
	}
	if _, err := s.git(ctx, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := s.git(ctx, "commit", "-q", "--allow-empty", "--no-verify", "-m", "tau"); err != nil {
		return "", err
	}
	out, err := s.git(ctx, "rev-parse", "HEAD")

	return strings.TrimSpace(string(out)), err
}

// excludeNew leaves out of the snapshots what is new in the tree and must not
// go in: git repositories, and files over the budget.
//
// git would record a nested repository as its commit, which misses edits to its
// files, and refuses one with nothing committed, failing the whole snapshot.
// They are the untracked entries git lists as directories.
//
// The new files of a snapshot together get s.budget bytes; the largest are
// left out until the rest fit. The first snapshot finds every file new, so this
// bounds it too. A left-out file stays out, whatever its size later.
func (s *Set) excludeNew(ctx context.Context) error {
	out, err := s.git(ctx, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	var nested []string
	var files []skipped
	var total int64
	for _, rel := range strings.Split(string(out), "\x00") {
		if dir, ok := strings.CutSuffix(rel, "/"); ok {
			nested = append(nested, dir)
			continue
		}
		info, err := os.Lstat(filepath.Join(s.root, filepath.FromSlash(rel)))
		if rel == "" || err != nil || strings.Contains(rel, "\n") {
			// A newline cannot be spelled in an exclude pattern.
			continue
		}
		files = append(files, skipped{rel, info.Size()})
		total += info.Size()
	}
	var large []skipped
	if total > s.budget {
		slices.SortFunc(files, func(a, b skipped) int { return cmp.Compare(b.size, a.size) })
		for _, f := range files {
			if total <= s.budget {
				break
			}
			large = append(large, f)
			total -= f.size
		}
	}
	if len(nested) == 0 && len(large) == 0 {
		return nil
	}
	s.mu.Lock()
	s.nested = append(s.nested, nested...)
	s.large = append(s.large, large...)
	s.mu.Unlock()

	return s.writeExclude()
}

// writeExclude writes the snapshot repository's excludes: the fixed ones, and
// each nested repository and large file, anchored at the root.
func (s *Set) writeExclude() error {
	var b strings.Builder
	b.WriteString(s.exclude)
	s.mu.Lock()
	for _, dir := range s.nested {
		b.WriteString("/" + escapeGlob(dir) + "/\n")
	}
	for _, f := range s.large {
		b.WriteString("/" + escapeGlob(f.rel) + "\n")
	}
	s.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(s.gitDir, "info"), 0o700); err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(s.gitDir, "info", "exclude"), []byte(b.String()), 0o600)
}

// escapeGlob quotes a path for an exclude pattern, so it matches only itself.
func escapeGlob(path string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`, ` `, `\ `).Replace(path)
}

// below is dir relative to root, in git's spelling, when dir is inside root.
// The two are compared by the files they name, so a launch directory spelled
// in another case, or through a link, still finds the state directory in it.
func below(root, dir string) (string, bool) {
	want, err := os.Stat(root)
	if err != nil {
		return "", false
	}
	for p := filepath.Clean(dir); p != filepath.Dir(p); p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(want, info) {
			if p == filepath.Clean(dir) {
				return "", false
			}
			rel, err := filepath.Rel(p, dir)
			return filepath.ToSlash(rel), err == nil
		}
	}

	return "", false
}

// errTooLarge is a snapshot's file that is not read into memory.
var errTooLarge = errors.New("too large to show")

// blob reports whether path is a file in a snapshot, and its size there. A
// directory at that path is not one: its files are changes of their own.
func (s *Set) blob(ctx context.Context, commit, path string) (bool, int64, error) {
	out, err := s.git(ctx, "ls-tree", "-l", "-z", commit, "--", s.rel(path))
	if err != nil || len(out) == 0 {
		return false, 0, err
	}
	// <mode> SP <type> SP <object> SP <size> TAB <path>
	meta, _, _ := strings.Cut(string(out), "\t")
	fields := strings.Fields(meta)
	if len(fields) != 4 || fields[1] != "blob" {
		return false, 0, nil
	}
	size, err := strconv.ParseInt(fields[3], 10, 64)

	return err == nil, size, err
}

// baseContent is path's content in a snapshot, and whether it was there. A
// file over the size limit is reported but not read: a turn that rewrote a
// large file would otherwise load it whole at every turn's end.
func (s *Set) baseContent(ctx context.Context, commit, path string) ([]byte, bool, error) {
	exists, size, err := s.blob(ctx, commit, path)
	if err != nil || !exists {
		return nil, false, err
	}
	if size > fsutil.MaxFileBytes {
		return nil, true, errTooLarge
	}
	data, err := s.git(ctx, "cat-file", "blob", commit+":"+s.rel(path))

	return data, true, err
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
		switch {
		case ctx.Err() != nil:
			msg = context.Cause(ctx).Error()
		case msg == "":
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
	// The kind leads, so a link whose target spells a file's bytes, or a
	// directory where a file was, does not pass for the file the turn left.
	kind := byte(1)
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		kind = 2
	case info.IsDir():
		kind = 3
	}
	data, _ := readLink(path)

	return sha256.Sum256(append([]byte{kind}, data...))
}
