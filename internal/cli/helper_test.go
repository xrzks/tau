package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/xrzks/tau/internal/testutil"
)

// golden compares headless output with one file per case.
func golden(t *testing.T, name, got string) {
	t.Helper()
	testutil.Golden(t, filepath.Join("testdata", "headless", name+".golden"), []byte(got))
}

// isolateState points the session store at a fresh directory and returns it.
func isolateState(t *testing.T) string {
	t.Helper()

	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)

	return state
}

// cliEnv gives Main a hermetic environment to resolve configuration from and
// returns the state directory. Tests override what they care about afterwards.
func cliEnv(t *testing.T) string {
	t.Helper()

	state := isolateState(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "test")
	t.Setenv("TAU_MODEL", "")
	t.Setenv("TAU_COMPACT_MODEL", "")
	t.Setenv("TAU_BASE_URL", "")
	t.Setenv("TAU_REASONING_EFFORT", "")
	t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")

	return state
}

// sseServer answers every request with one content delta and the done marker.
// onRequest sees the request when a test asserts on what went over the wire.
func sseServer(t *testing.T, answer string, onRequest func(*http.Request)) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if onRequest != nil {
			onRequest(r)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", answer)
	}))
	t.Cleanup(srv.Close)

	return srv
}
