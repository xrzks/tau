package tool

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// maxFileBytes bounds the bytes one tool call may touch, so a huge file cannot
// exhaust memory and a huge write cannot fill the disk.
const maxFileBytes = 8 << 20

// sniffBytes bounds the prefix inspected when deciding whether a file is
// binary.
const sniffBytes = 8000

// readFileBounded reads a regular file, refusing anything over maxFileBytes, and
// returns its FileInfo.
func readFileBounded(path string) ([]byte, os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if info.IsDir() {
		return nil, nil, fmt.Errorf("%s is a directory", path)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxFileBytes {
		return nil, nil, fmt.Errorf("%s is %d bytes; the limit is %d bytes", path, info.Size(), maxFileBytes)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > maxFileBytes {
		return nil, nil, fmt.Errorf("%s exceeds the %d byte limit", path, maxFileBytes)
	}

	return data, info, nil
}

// allCRLF reports whether every line in data ends in CRLF, including the last.
func allCRLF(data []byte) bool {
	n := bytes.Count(data, []byte("\n"))

	return n > 0 && n == bytes.Count(data, []byte("\r\n"))
}

// writeAtomic writes data via a temp file in the destination directory so a crash
// cannot leave a half-written file. The temp file is synced before the rename and
// the directory after it, so power loss cannot persist the rename without the
// data.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if len(data) > maxFileBytes {
		return fmt.Errorf("content is %d bytes; the limit is %d bytes", len(data), maxFileBytes)
	}

	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tau-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()

	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}

	syncDir(dir)

	return nil
}

// syncDir flushes the directory entry so a completed rename survives power loss.
// Best effort: not every platform or filesystem allows syncing a directory.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer func() { _ = d.Close() }()

	_ = d.Sync()
}
