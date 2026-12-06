package ports

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The parsers here read what the operating system reports about ports. They
// live outside the per-OS files so their tests run on every platform.

// portRange is an inclusive range of TCP ports.
type portRange struct {
	start int
	end   int
}

// parseExcludedPortRanges reads the output of
// `netsh interface ipv4 show excludedportrange protocol=tcp`. Its headings
// are translated with the Windows display language, so only lines of two
// port numbers count, optionally followed by the "*" that marks an
// administered exclusion. Every other line is ignored.
func parseExcludedPortRanges(output string) []portRange {
	var ranges []portRange
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 && !(len(fields) == 3 && fields[2] == "*") {
			continue
		}
		start, startErr := parsePort(fields[0])
		end, endErr := parsePort(fields[1])
		if startErr != nil || endErr != nil || start > end {
			continue
		}
		ranges = append(ranges, portRange{start: start, end: end})
	}
	return ranges
}

func portInRanges(port int, ranges []portRange) bool {
	for _, excluded := range ranges {
		if port >= excluded.start && port <= excluded.end {
			return true
		}
	}
	return false
}

// parseLsofOwner reads `lsof -Fpc` output: a "p<pid>" line starts each
// process and a "c<command>" line names it. Other fields, such as the "f"
// lines lsof adds for each file, are ignored. The first process is the
// owner; found is false when there is none.
func parseLsofOwner(output string) (owner PortProcess, found bool) {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			if found {
				return owner, true
			}
			pid, err := strconv.Atoi(line[1:])
			if err != nil || pid <= 0 {
				continue
			}
			owner = PortProcess{PID: pid}
			found = true
		case 'c':
			if found && owner.Name == "" {
				owner.Name = line[1:]
			}
		}
	}
	return owner, found
}

// procNetTCPListen is the "st" column value of a listening socket in
// /proc/net/tcp and /proc/net/tcp6.
const procNetTCPListen = "0A"

// parseProcNetTCPListeners returns the inodes of the sockets listening on
// port in the contents of /proc/net/tcp or /proc/net/tcp6. Lines that do not
// parse, such as the heading, are skipped.
func parseProcNetTCPListeners(content string, port int) []uint64 {
	var inodes []uint64
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[3] != procNetTCPListen {
			continue
		}
		separator := strings.LastIndexByte(fields[1], ':')
		if separator < 0 {
			continue
		}
		localPort, err := strconv.ParseUint(fields[1][separator+1:], 16, 16)
		if err != nil || int(localPort) != port {
			continue
		}
		inode, err := strconv.ParseUint(fields[9], 10, 64)
		if err != nil || inode == 0 {
			continue
		}
		inodes = append(inodes, inode)
	}
	return inodes
}

// parseSocketInode reads the inode out of a /proc/<pid>/fd link to a
// socket, "socket:[12345]".
func parseSocketInode(link string) (uint64, bool) {
	inner, ok := strings.CutPrefix(link, "socket:[")
	if !ok {
		return 0, false
	}
	inner, ok = strings.CutSuffix(inner, "]")
	if !ok {
		return 0, false
	}
	inode, err := strconv.ParseUint(inner, 10, 64)
	if err != nil {
		return 0, false
	}
	return inode, true
}

// tcpTableLayout is where GetExtendedTcpTable puts each field of one row of
// a TCP_TABLE_OWNER_PID_ALL table, in bytes from the row's start.
type tcpTableLayout struct {
	rowSize  int
	stateAt  int
	portAt   int
	owningAt int
}

// tcp4OwnerPIDLayout is MIB_TCPROW_OWNER_PID.
func tcp4OwnerPIDLayout() tcpTableLayout {
	return tcpTableLayout{rowSize: 24, stateAt: 0, portAt: 8, owningAt: 20}
}

// tcp6OwnerPIDLayout is MIB_TCP6ROW_OWNER_PID.
func tcp6OwnerPIDLayout() tcpTableLayout {
	return tcpTableLayout{rowSize: 56, stateAt: 48, portAt: 20, owningAt: 52}
}

// mibTCPStateListen is MIB_TCP_STATE_LISTEN.
const mibTCPStateListen = 2

// tcpTableHeaderSize is the dwNumEntries that starts a table.
const tcpTableHeaderSize = 4

var errTruncatedTCPTable = errors.New("TCP table is shorter than its entry count")

// parseTCPOwnerTable finds the process that holds port in a table
// GetExtendedTcpTable filled in. The table's DWORDs are little-endian, but
// a row's port is in network byte order in the low two bytes of its DWORD.
// A listening row wins over any other row on the port.
func parseTCPOwnerTable(table []byte, layout tcpTableLayout, port int) (pid int, found bool, err error) {
	if len(table) < tcpTableHeaderSize {
		return 0, false, fmt.Errorf("%w: %d bytes", errTruncatedTCPTable, len(table))
	}
	entries := int(binary.LittleEndian.Uint32(table))
	if len(table) < tcpTableHeaderSize+entries*layout.rowSize {
		return 0, false, fmt.Errorf("%w: %d entries in %d bytes", errTruncatedTCPTable, entries, len(table))
	}
	for i := range entries {
		row := table[tcpTableHeaderSize+i*layout.rowSize:][:layout.rowSize]
		if int(binary.BigEndian.Uint16(row[layout.portAt:])) != port {
			continue
		}
		rowPID := int(binary.LittleEndian.Uint32(row[layout.owningAt:]))
		if binary.LittleEndian.Uint32(row[layout.stateAt:]) == mibTCPStateListen {
			return rowPID, true, nil
		}
		if !found {
			pid, found = rowPID, true
		}
	}
	return pid, found, nil
}
