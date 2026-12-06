//go:build linux

package ports

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// procPortOwnerFinder finds a port's owner through /proc: the listening
// socket's inode from /proc/net/tcp{,6}, then the process with a descriptor
// linked to that socket. Only processes whose descriptors the orchestrator
// may read are visible, which in practice means the user's own.
type procPortOwnerFinder struct {
	procRoot string
}

// NewPortOwnerFinder returns the platform's PortOwnerFinder.
func NewPortOwnerFinder() PortOwnerFinder {
	return &procPortOwnerFinder{procRoot: "/proc"}
}

func (f *procPortOwnerFinder) FindOwner(ctx context.Context, port int) (PortOwner, error) {
	inodes := make(map[uint64]bool)
	for _, table := range []string{"net/tcp", "net/tcp6"} {
		content, err := os.ReadFile(filepath.Join(f.procRoot, table))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return PortOwner{}, fmt.Errorf("reading %s: %w", table, err)
		}
		for _, inode := range parseProcNetTCPListeners(string(content), port) {
			inodes[inode] = true
		}
	}
	if len(inodes) == 0 {
		return PortOwner{}, nil
	}

	entries, err := os.ReadDir(f.procRoot)
	if err != nil {
		return PortOwner{}, fmt.Errorf("listing processes: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return PortOwner{}, fmt.Errorf("looking for the owner of port %d: %w", port, err)
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() {
			continue
		}
		if !f.holdsSocket(pid, inodes) {
			continue
		}
		return PortOwner{Process: &PortProcess{Name: f.processName(pid), PID: pid}}, nil
	}
	return PortOwner{}, nil
}

// holdsSocket reports whether pid has a descriptor on one of inodes. A
// process whose descriptors cannot be read, because it belongs to another
// user or has exited, holds nothing visible.
func (f *procPortOwnerFinder) holdsSocket(pid int, inodes map[uint64]bool) bool {
	fdDir := filepath.Join(f.procRoot, strconv.Itoa(pid), "fd")
	descriptors, err := os.ReadDir(fdDir)
	if err != nil {
		return false
	}
	for _, descriptor := range descriptors {
		link, err := os.Readlink(filepath.Join(fdDir, descriptor.Name()))
		if err != nil {
			continue
		}
		if inode, ok := parseSocketInode(link); ok && inodes[inode] {
			return true
		}
	}
	return false
}

// processName is the process's command name, or empty when it exited after
// its descriptors were read.
func (f *procPortOwnerFinder) processName(pid int) string {
	comm, err := os.ReadFile(filepath.Join(f.procRoot, strconv.Itoa(pid), "comm"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(comm))
}
