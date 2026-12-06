//go:build windows

package ports

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Values of the IP Helper API's GetExtendedTcpTable.
const (
	afInet              = 2
	afInet6             = 23
	tcpTableOwnerPIDAll = 5
)

// tcpTableAttempts bounds the calls made to size a TCP table: it can grow
// between the call that reports its size and the one that fills it.
const tcpTableAttempts = 4

// imageNameCapacity is the UTF-16 units read of a process's image path, the
// long-path limit.
const imageNameCapacity = 32768

// windowsPortOwnerFinder finds a port's owner through the IP Helper API, and
// whether the port falls in a range Windows excludes (Hyper-V and WSL reserve
// such ranges, and binding inside one fails with WSAEACCES although no
// process holds the port).
type windowsPortOwnerFinder struct {
	getExtendedTCPTable *windows.LazyProc
}

// NewPortOwnerFinder returns the platform's PortOwnerFinder.
func NewPortOwnerFinder() PortOwnerFinder {
	return &windowsPortOwnerFinder{
		getExtendedTCPTable: windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable"),
	}
}

func (f *windowsPortOwnerFinder) FindOwner(ctx context.Context, port int) (PortOwner, error) {
	var owner PortOwner
	var failures []error

	pid, found, err := f.owningPID(port)
	if err != nil {
		failures = append(failures, err)
	}
	if found {
		name, err := imageName(uint32(pid))
		if err != nil {
			failures = append(failures, fmt.Errorf("naming process %d: %w", pid, err))
		}
		owner.Process = &PortProcess{Name: name, PID: pid}
	}

	reserved, err := excludedByWindows(ctx, port)
	if err != nil {
		failures = append(failures, err)
	}
	owner.Reserved = reserved
	return owner, errors.Join(failures...)
}

func (f *windowsPortOwnerFinder) owningPID(port int) (int, bool, error) {
	if err := f.getExtendedTCPTable.Find(); err != nil {
		return 0, false, fmt.Errorf("loading GetExtendedTcpTable: %w", err)
	}
	families := []struct {
		family uint32
		layout tcpTableLayout
	}{
		{family: afInet, layout: tcp4OwnerPIDLayout()},
		{family: afInet6, layout: tcp6OwnerPIDLayout()},
	}
	for _, family := range families {
		table, err := f.tcpTable(family.family)
		if err != nil {
			return 0, false, err
		}
		pid, found, err := parseTCPOwnerTable(table, family.layout, port)
		if err != nil || found {
			return pid, found, err
		}
	}
	return 0, false, nil
}

// tcpTable returns the TCP_TABLE_OWNER_PID_ALL table of family.
func (f *windowsPortOwnerFinder) tcpTable(family uint32) ([]byte, error) {
	size := uint32(tcpTableHeaderSize)
	for range tcpTableAttempts {
		table := make([]byte, size)
		result, _, _ := f.getExtendedTCPTable.Call(
			uintptr(unsafe.Pointer(&table[0])),
			uintptr(unsafe.Pointer(&size)),
			0,
			uintptr(family),
			tcpTableOwnerPIDAll,
			0,
		)
		switch errno := syscall.Errno(result); errno {
		case windows.ERROR_SUCCESS:
			return table, nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
			continue
		default:
			return nil, fmt.Errorf("GetExtendedTcpTable: %w", errno)
		}
	}
	return nil, fmt.Errorf("GetExtendedTcpTable: the table kept growing over %d attempts", tcpTableAttempts)
}

// imageName is the file name of pid's executable. Protected processes, such
// as System, refuse to be opened.
func imageName(pid uint32) (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(process)
	buffer := make([]uint16, imageNameCapacity)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(process, 0, &buffer[0], &size); err != nil {
		return "", err
	}
	return filepath.Base(windows.UTF16ToString(buffer[:size])), nil
}

// excludedByWindows reports whether port is in an excluded port range. The
// command is started without a console window: the orchestrator may run
// without one, and netsh would otherwise flash one open.
func excludedByWindows(ctx context.Context, port int) (bool, error) {
	command := exec.CommandContext(ctx, "netsh", "interface", "ipv4", "show", "excludedportrange", "protocol=tcp")
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	output, err := command.Output()
	if err != nil {
		return false, fmt.Errorf("listing excluded port ranges: %w", err)
	}
	return portInRanges(port, parseExcludedPortRanges(string(output))), nil
}
