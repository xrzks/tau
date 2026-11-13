package tool

import "github.com/xrzks/tau/internal/fsutil"

// maxFileBytes bounds the bytes one tool call may touch.
const maxFileBytes = fsutil.MaxFileBytes

// readFileBounded reads a regular file, refusing anything over maxFileBytes.
func readFileBounded(path string) ([]byte, error) {
	return fsutil.ReadFileBounded(path)
}
