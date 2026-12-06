//go:build !windows && !linux

package ports

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
)

// lsofPortOwnerFinder finds a port's owner with lsof, which macOS ships and
// the BSDs commonly have. Without lsof no owner is reported.
type lsofPortOwnerFinder struct{}

// NewPortOwnerFinder returns the platform's PortOwnerFinder.
func NewPortOwnerFinder() PortOwnerFinder {
	return lsofPortOwnerFinder{}
}

func (lsofPortOwnerFinder) FindOwner(ctx context.Context, port int) (PortOwner, error) {
	path, err := exec.LookPath("lsof")
	if errors.Is(err, exec.ErrNotFound) {
		return PortOwner{}, nil
	}
	if err != nil {
		return PortOwner{}, fmt.Errorf("finding lsof: %w", err)
	}
	output, err := exec.CommandContext(ctx, path, "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fpc").Output()
	var exitErr *exec.ExitError
	// lsof exits 1 when it finds nothing to list.
	if err != nil && !(errors.As(err, &exitErr) && ctx.Err() == nil) {
		return PortOwner{}, fmt.Errorf("running lsof: %w", err)
	}
	owner, found := parseLsofOwner(string(output))
	if !found {
		return PortOwner{}, nil
	}
	return PortOwner{Process: &owner}, nil
}
