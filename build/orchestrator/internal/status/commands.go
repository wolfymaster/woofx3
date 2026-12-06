package status

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"orchestrator/internal/ports"
)

// errMissingCommand is a command line without a command.
var errMissingCommand = errors.New(`no "command"`)

// commandLine is one supervisor command on stdin.
type commandLine struct {
	Command ports.PortCommand `json:"command"`
}

// CommandReader reads supervisor commands from the orchestrator's stdin, one
// JSON object per line, and notices when stdin closes. The supervisor holds
// the other end of stdin, so EOF means it has gone, even when it was killed
// without a chance to stop the orchestrator.
//
// Its goroutine ends when stdin closes. A blocked read cannot be interrupted
// portably, so there is no other way to stop it; it holds nothing but stdin
// and ends with the process.
type CommandReader struct {
	commands chan ports.PortCommand
	ctx      context.Context
	cancel   context.CancelCauseFunc
	logger   *slog.Logger
}

// errStdinClosed is the cause of a CommandReader's context ending.
var errStdinClosed = errors.New("standard input closed")

// StartCommandReader reads commands from input until it closes.
func StartCommandReader(input io.Reader, logger *slog.Logger) *CommandReader {
	ctx, cancel := context.WithCancelCause(context.Background())
	reader := &CommandReader{commands: make(chan ports.PortCommand), ctx: ctx, cancel: cancel, logger: logger}
	go reader.run(input)
	return reader
}

// Commands delivers each valid command. A command waits until it is
// received, so whoever is not waiting for a decision must still receive
// and ignore them.
func (r *CommandReader) Commands() <-chan ports.PortCommand {
	return r.commands
}

// Context ends once stdin closes or cannot be read.
func (r *CommandReader) Context() context.Context {
	return r.ctx
}

func (r *CommandReader) run(input io.Reader) {
	// A line longer than the scanner's 64 KiB limit is not a command; the
	// read then fails and stops the orchestrator as if stdin had closed.
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		command, err := parseCommandLine(line)
		if err != nil {
			r.logger.Warn("Ignoring a supervisor command that is not valid", "error", err)
			continue
		}
		r.commands <- command
	}
	if err := scanner.Err(); err != nil {
		r.logger.Warn("Reading standard input failed, stopping as if it had closed", "error", err)
		r.cancel(fmt.Errorf("%w: %w", errStdinClosed, err))
		return
	}
	r.cancel(errStdinClosed)
}

// parseCommandLine reads one command line strictly: one JSON object with a
// known command and nothing else.
func parseCommandLine(line []byte) (ports.PortCommand, error) {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	var parsed commandLine
	if err := decoder.Decode(&parsed); err != nil {
		return 0, fmt.Errorf("parsing a command line: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return 0, errors.New("parsing a command line: more than one value")
	}
	if parsed.Command == 0 {
		return 0, errMissingCommand
	}
	return parsed.Command, nil
}
