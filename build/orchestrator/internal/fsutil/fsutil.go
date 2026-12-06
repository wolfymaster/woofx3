// Package fsutil writes the orchestrator's state files so that a crash leaves
// either the previous file or the complete new one, never a truncated one.
package fsutil

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// WriteFileAtomic writes data to dir/name so that the file is either absent
// or complete: it is written beside its destination, flushed, and renamed
// into place. A crash part way leaves a temporary file, never a truncated
// one. dir must exist.
func WriteFileAtomic(dir, name string, data []byte, mode fs.FileMode) error {
	temp, err := os.CreateTemp(dir, "."+name+".*.tmp")
	if err != nil {
		return fmt.Errorf("creating a temporary file in %s: %w", dir, err)
	}
	tempPath := temp.Name()
	committed := false
	defer func() {
		if !committed {
			// Best effort: the write already failed, and a stray temporary
			// file is never read in place of the real one.
			_ = temp.Close()
			_ = os.Remove(tempPath)
		}
	}()
	if err := temp.Chmod(mode); err != nil {
		return fmt.Errorf("restricting %s: %w", tempPath, err)
	}
	if _, err := temp.Write(data); err != nil {
		return fmt.Errorf("writing %s: %w", tempPath, err)
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("flushing %s: %w", tempPath, err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", tempPath, err)
	}
	path := filepath.Join(dir, name)
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("renaming %s to %s: %w", tempPath, path, err)
	}
	committed = true
	return syncDirectory(dir)
}

// syncDirectory flushes dir's entries, so a rename into it survives a power
// loss. Windows cannot open a directory for writing and commits renames to
// disk itself, so there is nothing to do there.
func syncDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	handle, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("opening %s: %w", dir, err)
	}
	syncErr := handle.Sync()
	closeErr := handle.Close()
	if syncErr != nil {
		return fmt.Errorf("flushing %s: %w", dir, syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("closing %s: %w", dir, closeErr)
	}
	return nil
}
