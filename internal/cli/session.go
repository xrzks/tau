package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/fsutil"
)

// sessionFiles lists the transcripts, newest first. The timestamp filename
// prefix sorts lexicographically, so a reverse sort is chronological.
func sessionFiles() ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(fsutil.SessionDir(), "*.jsonl"))
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(paths)))

	return paths, nil
}

// latestSession finds the newest transcript recorded in cwd.
func latestSession(cwd string) (string, error) {
	paths, err := sessionFiles()
	if err != nil {
		return "", err
	}
	want := filepath.Clean(cwd)
	for _, path := range paths {
		got, err := sessionCwd(path)
		if err != nil {
			continue
		}
		if filepath.Clean(got) == want {
			return path, nil
		}
	}

	return "", fmt.Errorf("no session to continue in %s", cwd)
}

// sessionCwd reads a transcript's last recorded working directory without
// replaying it, so --continue can find the file and let the real load report
// anything wrong with it.
func sessionCwd(path string) (string, error) {
	s, err := readSummary(path)
	if err != nil {
		return "", err
	}

	return s.Cwd, nil
}

// readSummary scans one transcript for the session list.
func readSummary(path string) (agent.SessionSummary, error) {
	f, err := os.Open(path)
	if err != nil {
		return agent.SessionSummary{}, err
	}
	defer func() { _ = f.Close() }()

	return agent.ReadSummary(f)
}

// prepareAppend makes the end of a transcript safe to append to. A valid final
// record needs only the newline its writer lost; a partial one is cut away so
// it cannot swallow the record that follows.
func prepareAppend(f *os.File, truncated bool) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() == 0 {
		return nil
	}

	var last [1]byte
	if _, err := f.ReadAt(last[:], fi.Size()-1); err != nil {
		return err
	}
	if last[0] == '\n' {
		return nil
	}
	if !truncated {
		_, err := f.Write([]byte("\n"))

		return err
	}

	off, err := lastNewline(f, fi.Size())
	if err != nil {
		return err
	}

	return f.Truncate(off)
}

// lastNewline is the offset just past the final newline in the first size
// bytes, or zero when there is none.
func lastNewline(f *os.File, size int64) (int64, error) {
	const chunk = 4096
	buf := make([]byte, chunk)
	for end := size; end > 0; {
		start := end - chunk
		if start < 0 {
			start = 0
		}
		n, err := f.ReadAt(buf[:end-start], start)
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		if err != nil && err != io.EOF {
			return 0, err
		}
		end = start
	}

	return 0, nil
}

var errSessionInUse = errors.New("session is already in use")

// lockSession takes exclusive ownership before replaying or writing a
// transcript. Closing the descriptor or exiting the process releases the lock;
// a competing resume fails rather than waiting on an active conversation.
func lockSession(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EWOULDBLOCK {
			return fmt.Errorf("%s: %w", f.Name(), errSessionInUse)
		}
		if err != nil {
			return &os.PathError{Op: "lock session", Path: f.Name(), Err: err}
		}

		return nil
	}
}

// openResumedSession locks, replays and prepares an existing transcript while
// retaining exclusive ownership. Runtime configuration changes only after all
// startup writes succeed, so a failed resume leaves the configuration intact.
func openResumedSession(path string, info agent.Info, cfg *config) (*agent.Session, *agent.Replay, func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, nil, err
	}
	adopted := false
	defer func() {
		if !adopted {
			_ = f.Close()
		}
	}()
	if err := lockSession(f); err != nil {
		return nil, nil, nil, err
	}
	// Read through the locked descriptor, not a snapshot taken before locking.
	replay, err := agent.LoadSession(f)
	if err != nil {
		return nil, nil, nil, err
	}
	if replay.Seq == 0 {
		return nil, nil, nil, errors.New("session has no complete records")
	}
	if err := prepareAppend(f, replay.Truncated); err != nil {
		return nil, nil, nil, err
	}

	effort := cfg.effort
	if replay.Effort != "" {
		effort = replay.Effort
	}
	info.Session = replay.Sid
	if info.Session == "" {
		info.Session = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	s := agent.NewSession(f, info)
	s.Resume(replay.Seq)
	for _, msg := range replay.Repairs {
		if err := s.Record(msg); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := s.RecordConfig(agent.SessionConfig{
		Effort:  effort,
		BaseURL: cfg.baseURL,
		Resumed: true,
	}); err != nil {
		return nil, nil, nil, err
	}

	cfg.effort = effort
	adopted = true

	return s, replay, func() { _ = f.Close() }, nil
}

// resumeNotice says which session continues and what it could not carry
// forward.
func resumeNotice(replay *agent.Replay) string {
	text := "continuing session " + replay.Sid
	if replay.Truncated {
		text += "; the final record was incomplete and was dropped"
	}

	return text
}

// withSession chains the transcript after the front end: every event reaches
// the front end first, then the session sink that records it.
func withSession(front agent.Events, session *agent.Session) agent.Events {
	if session == nil {
		return front
	}
	recorder := agent.NewSessionSink(session, front)

	return func(e agent.Event) {
		if front != nil {
			front(e)
		}
		e.Record(recorder)
	}
}
