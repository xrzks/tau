// Package change holds the edits the model proposes until the user decides on
// them. Nothing here touches a project file before the user approves it: the
// edit tools stage changes in a Set, the front end shows each one as a diff, and
// an approved change goes to an apply.Applier.
package change

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/xrzks/tau/internal/apply"
	"github.com/xrzks/tau/internal/fsutil"
)

// Change is one file's pending change.
type Change struct {
	// Path is where the file ends up.
	Path string
	// From is the file a rename moves, or empty.
	From string
	// Old is the content when the change was first staged: of From for a
	// rename, of Path otherwise. Existed reports whether there was a file.
	Old     []byte
	Existed bool
	// New is the content to write. Deleted removes the file instead.
	New     []byte
	Deleted bool
}

// Kind is the one-letter status git would give the change.
func (c Change) Kind() string {
	switch {
	case c.Deleted:
		return "D"
	case c.From != "":
		return "R"
	case !c.Existed:
		return "A"
	}

	return "M"
}

// Set is the changes staged in one session, plus the paths outside the launch
// directory the user has named and so allowed edits to.
type Set struct {
	// root is the launch directory.
	root string
	// scratch is the session's scratch directory, which tools write directly
	// and which is never staged.
	scratch string

	mu       sync.Mutex
	mentions []string
	order    []string
	changes  map[string]*Change
}

// NewSet returns an empty set for edits under root.
func NewSet(root, scratch string) *Set {
	return &Set{root: filepath.Clean(root), scratch: scratch, changes: map[string]*Change{}}
}

// Root is the launch directory edits are relative to.
func (s *Set) Root() string { return s.root }

// Mention records the @paths in text, so edits outside the launch directory may
// touch them. A directory allows everything below it.
func (s *Set) Mention(text string) {
	paths := Mentions(text)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range paths {
		p = s.abs(p)
		if !contains(s.mentions, p) {
			s.mentions = append(s.mentions, p)
		}
	}
}

// Resolve turns a path the model gave into an absolute one and checks that it
// may be edited: it is under the launch directory or a path the user named, and
// it is not in the scratch directory.
func (s *Set) Resolve(path string) (string, error) {
	if path == "" {
		return "", errors.New("path is empty")
	}
	path = s.abs(path)
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.scratch != "" && fsutil.Within(path, s.scratch) {
		return "", fmt.Errorf("%s is in the scratch directory, which is written directly, not edited", path)
	}
	// A symlink must not carry an edit somewhere the user did not allow, so the
	// path is checked as written and as it resolves.
	if !s.allowed(path) || !s.allowed(realPath(path)) {
		return "", fmt.Errorf("%s is outside %s; the user has to name it with @ before it can be edited", path, s.root)
	}

	return path, nil
}

// allowed reports whether path is under the root or a mentioned path.
func (s *Set) allowed(path string) bool {
	for _, dir := range append([]string{s.root}, s.mentions...) {
		if fsutil.Within(path, dir) || fsutil.Within(path, realPath(dir)) {
			return true
		}
	}

	return false
}

// abs makes path absolute against the root, expanding a leading ~.
func (s *Set) abs(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[1:])
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}

	return filepath.Clean(path)
}

// Content is a file as the model's edits left it: the staged content when there
// is a change, the file on disk otherwise. exists is false for a file that does
// not exist or that a staged change removed.
func (s *Set) Content(path string) (data []byte, exists bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.content(path)
}

func (s *Set) content(path string) ([]byte, bool, error) {
	if c, ok := s.changes[path]; ok {
		if c.Deleted {
			return nil, false, nil
		}
		return c.New, true, nil
	}
	if s.movedAway(path) {
		return nil, false, nil
	}

	return readDisk(path)
}

// Staged returns path's content when a staged change involves it: the new
// content, or exists false when the change removes or moves it away. staged is
// false when no change touches path.
func (s *Set) Staged(path string) (data []byte, exists, staged bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if c, ok := s.changes[path]; ok {
		return c.New, !c.Deleted, true
	}
	if s.movedAway(path) {
		return nil, false, true
	}

	return nil, false, false
}

// movedAway reports whether a staged rename moves path elsewhere.
func (s *Set) movedAway(path string) bool {
	for _, c := range s.changes {
		if c.From == path {
			return true
		}
	}

	return false
}

// readDisk reads a text file, reporting a missing one as not existing.
func readDisk(path string) ([]byte, bool, error) {
	data, err := fsutil.ReadFileBounded(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if fsutil.IsBinary(data) {
		return nil, false, fmt.Errorf("%s is binary", path)
	}

	return data, true, nil
}

// Stage sets a file's new content. path must come from Resolve.
func (s *Set) Stage(path string, data []byte) error {
	if len(data) > fsutil.MaxFileBytes {
		return fmt.Errorf("content is %d bytes; the limit is %d bytes", len(data), fsutil.MaxFileBytes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	c, err := s.change(path)
	if err != nil {
		return err
	}
	c.New, c.Deleted = bytes.Clone(data), false
	s.settle(c)

	return nil
}

// Delete stages a file's removal. path must come from Resolve.
func (s *Set) Delete(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists, err := s.content(path); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("%s does not exist", path)
	}
	c, err := s.change(path)
	if err != nil {
		return err
	}
	switch {
	case c.From != "":
		// Removing a moved file is removing the file it was moved from.
		s.drop(c.Path)
		c, err = s.change(c.From)
		if err != nil {
			return err
		}
		c.Deleted = true
	case !c.Existed:
		// A file the model created and then removed was never there.
		s.drop(path)
	default:
		c.Deleted = true
	}

	return nil
}

// Move stages a rename. Both paths must come from Resolve.
func (s *Set) Move(from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, exists, err := s.content(from)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%s does not exist", from)
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s already exists", to)
	}
	if _, staged := s.changes[to]; staged {
		return fmt.Errorf("%s already exists", to)
	}

	moved := &Change{Path: to, New: data}
	if c, ok := s.changes[from]; ok {
		s.drop(from)
		moved.From, moved.Old, moved.Existed = c.From, c.Old, c.Existed
		if c.From == "" && c.Existed {
			moved.From = from
		}
	} else {
		moved.From, moved.Old, moved.Existed = from, data, true
	}
	s.add(moved)
	s.settle(moved)

	return nil
}

// change returns path's change, starting one from the file on disk.
func (s *Set) change(path string) (*Change, error) {
	if c, ok := s.changes[path]; ok {
		return c, nil
	}
	if s.movedAway(path) {
		// The path is free again; what was there is moving, not changing.
		c := &Change{Path: path}
		s.add(c)
		return c, nil
	}
	data, exists, err := readDisk(path)
	if err != nil {
		return nil, err
	}
	c := &Change{Path: path, Old: data, Existed: exists, New: data}
	s.add(c)

	return c, nil
}

// settle drops a change that no longer changes anything.
func (s *Set) settle(c *Change) {
	if c.From == "" && c.Existed && !c.Deleted && bytes.Equal(c.Old, c.New) {
		s.drop(c.Path)
	}
}

func (s *Set) add(c *Change) {
	s.changes[c.Path] = c
	s.order = append(s.order, c.Path)
}

func (s *Set) drop(path string) {
	delete(s.changes, path)
	for i, p := range s.order {
		if p == path {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

// Pending is every staged change, in the order they were first staged.
func (s *Set) Pending() []Change {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]Change, 0, len(s.order))
	for _, p := range s.order {
		out = append(out, *s.changes[p])
	}

	return out
}

// Get returns path's staged change.
func (s *Set) Get(path string) (Change, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.changes[path]
	if !ok {
		return Change{}, false
	}

	return *c, true
}

// Len is the number of staged changes.
func (s *Set) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.order)
}

// Drop discards path's change.
func (s *Set) Drop(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.drop(path)
}

// Apply makes path's change with a and takes it out of the set. A file that
// changed on disk since the change was staged still takes the change when the
// two do not overlap.
func (s *Set) Apply(path string, a apply.Applier) error {
	c, ok := s.Get(path)
	if !ok {
		return fmt.Errorf("%s has no pending change", path)
	}
	if err := applyChange(c, a); err != nil {
		return err
	}
	s.Drop(path)

	return nil
}

func applyChange(c Change, a apply.Applier) error {
	source := c.Path
	if c.From != "" {
		source = c.From
	}
	current, exists, err := readDisk(source)
	if err != nil {
		return err
	}

	switch {
	case !c.Existed:
		if exists && !bytes.Equal(current, c.New) {
			return fmt.Errorf("%s was created on disk since the change was staged", source)
		}
		return a.Apply(apply.Op{Kind: apply.Write, Path: c.Path, Data: c.New})
	case !exists:
		return fmt.Errorf("%s was removed since the change was staged", source)
	case c.Deleted:
		if !bytes.Equal(current, c.Old) {
			return fmt.Errorf("%s changed on disk since the removal was staged", source)
		}
		return a.Apply(apply.Op{Kind: apply.Remove, Path: c.Path})
	}

	merged, ok := merge(c.Old, c.New, current)
	if !ok {
		return fmt.Errorf("%s changed on disk since the change was staged, and the changes overlap", source)
	}
	if c.From != "" {
		if err := a.Apply(apply.Op{Kind: apply.Rename, Path: c.From, To: c.Path}); err != nil {
			return err
		}
		if bytes.Equal(merged, current) {
			return nil
		}
	}

	return a.Apply(apply.Op{Kind: apply.Write, Path: c.Path, Data: merged})
}

// realPath resolves the symlinks in path as far as it exists.
func realPath(path string) string {
	rest := ""
	for dir := path; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		if dir == filepath.Dir(dir) {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

func contains(list []string, s string) bool {
	for _, have := range list {
		if have == s {
			return true
		}
	}

	return false
}
