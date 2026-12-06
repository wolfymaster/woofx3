package ports

import (
	"errors"
	"fmt"
)

// PortCommand is a supervisor's decision about a port the boot is held on.
type PortCommand int

const (
	// CommandRetry checks the port again.
	CommandRetry PortCommand = iota + 1
	// CommandChangePort moves the saved browser source port to a free one.
	CommandChangePort
)

var errUnknownPortCommand = errors.New("unknown command")

func (c PortCommand) MarshalText() ([]byte, error) {
	switch c {
	case CommandRetry:
		return []byte("retry"), nil
	case CommandChangePort:
		return []byte("change_port"), nil
	}
	return nil, fmt.Errorf("%w: %d", errUnknownPortCommand, int(c))
}

func (c *PortCommand) UnmarshalText(text []byte) error {
	switch string(text) {
	case "retry":
		*c = CommandRetry
	case "change_port":
		*c = CommandChangePort
	default:
		return fmt.Errorf("%w: %q", errUnknownPortCommand, text)
	}
	return nil
}
