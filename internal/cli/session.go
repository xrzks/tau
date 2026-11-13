package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/fsutil"
)

// newSessionPath names the transcript for this process. The timestamp orders
// sessions; the pid keeps two processes started in the same instant out of one
// file.
func newSessionPath() string {
	stem := fmt.Sprintf("%s-%d", time.Now().Format("20060102T150405.000"), os.Getpid())

	return filepath.Join(fsutil.SessionDir(), stem+".jsonl")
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
