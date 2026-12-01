package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
)

// newSessionPath names the transcript for a new session. The timestamp orders
// sessions; the pid keeps two processes started in the same instant out of one
// file. A name another transcript already holds, such as the one /new left a
// moment ago, moves on to the next millisecond.
func newSessionPath() string {
	dir := fsutil.SessionDir()
	now := time.Now()
	for i := range 1000 {
		stem := fmt.Sprintf("%s-%d", now.Add(time.Duration(i)*time.Millisecond).Format("20060102T150405.000"), os.Getpid())
		path := filepath.Join(dir, stem+".jsonl")
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return path
		}
	}

	return filepath.Join(dir, fmt.Sprintf("%s-%d.jsonl", time.Now().Format("20060102T150405.000"), os.Getpid()))
}

// latestSession finds the newest transcript recorded in cwd. The timestamp
// filename prefix sorts lexicographically, so a reverse sort is chronological.
func latestSession(cwd string) (string, error) {
	paths, err := filepath.Glob(filepath.Join(fsutil.SessionDir(), "*.jsonl"))
	if err != nil {
		return "", err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(paths)))

	want := filepath.Clean(cwd)
	for _, path := range paths {
		if got, err := agent.SessionCwd(path); err == nil && filepath.Clean(got) == want {
			return path, nil
		}
	}

	return "", fmt.Errorf("no session to continue in %s", cwd)
}

// resumableSessions lists the transcripts recorded in cwd that /resume can
// switch to, the most recently used first, leaving out the session with id
// exclude and transcripts no question reached.
func resumableSessions(cwd, exclude string) ([]agent.SessionInfo, error) {
	paths, err := filepath.Glob(filepath.Join(fsutil.SessionDir(), "*.jsonl"))
	if err != nil {
		return nil, err
	}

	want := filepath.Clean(cwd)
	var sessions []agent.SessionInfo
	for _, path := range paths {
		info, err := agent.ReadSessionInfo(path)
		if err != nil || filepath.Clean(info.Cwd) != want || info.ID() == exclude || info.Questions == 0 {
			continue
		}
		sessions = append(sessions, info)
	}
	sort.SliceStable(sessions, func(i, j int) bool {
		return sessions[i].Modified.After(sessions[j].Modified)
	})

	return sessions, nil
}

// workspace is one session and what it holds while it runs: its transcript,
// the lock that keeps another tau off it, its scratch directory and the
// snapshots of the files it changes.
type workspace struct {
	session *agent.Session
	history []openai.Message
	lock    *sessionLock
	scratch string
	// changes are the files the session changed, or nil when it cannot edit;
	// snapshots is the repository behind them.
	changes   *change.Set
	snapshots string
}

// openWorkspace takes session for this process. It reports errSessionInUse
// when another tau runs it; a lock that cannot be taken for any other reason
// costs only the protection it gives.
func openWorkspace(session *agent.Session, history []openai.Message, cwd string, editable, hidden bool) (*workspace, error) {
	lock, err := lockSession(fsutil.SnapshotRoot(), session.ID())
	if errors.Is(err, errSessionInUse) {
		return nil, err
	}
	w := &workspace{
		session: session,
		history: history,
		lock:    lock,
		scratch: fsutil.ScratchDir(session.ID()),
	}
	if hidden {
		// tau starts in its state directory when the launch directory is
		// hidden; scratch is the better place for a relative path to land.
		if err := os.MkdirAll(w.scratch, 0o700); err == nil {
			_ = os.Chdir(w.scratch)
		}
	}
	if editable {
		// The snapshots only serve this process: what is pending is not
		// recorded, so a continued session starts with nothing to review.
		w.snapshots = fsutil.SnapshotDir(session.ID())
		w.changes = change.New(cwd, w.snapshots)
	}

	return w, nil
}

// close ends the session: its snapshots go first, then the lock that guarded
// them, then the transcript.
func (w *workspace) close() {
	if w.snapshots != "" {
		_ = os.RemoveAll(w.snapshots)
	}
	w.lock.release()
	_ = w.session.Close()
}
