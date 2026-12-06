package status

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"orchestrator/internal/ports"
)

func TestParseCommandLine(t *testing.T) {
	tests := []struct {
		line    string
		want    ports.PortCommand
		wantErr bool
	}{
		{line: `{"command":"retry"}`, want: ports.CommandRetry},
		{line: `{"command":"change_port"}`, want: ports.CommandChangePort},
		{line: `{"command":"reboot"}`, wantErr: true},
		{line: `{"command":"retry","port":1}`, wantErr: true},
		{line: `{"command":null}`, wantErr: true},
		{line: `{}`, wantErr: true},
		{line: `{"command":"retry"} {"command":"retry"}`, wantErr: true},
		{line: `{"command":"retry"}}`, wantErr: true},
		{line: `retry`, wantErr: true},
		{line: `["retry"]`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.line, func(t *testing.T) {
			got, err := parseCommandLine([]byte(test.line))
			if (err != nil) != test.wantErr || got != test.want {
				t.Errorf("parseCommandLine = %v, %v; want %v, error %v", got, err, test.want, test.wantErr)
			}
		})
	}
}

func TestTheCommandReaderDeliversValidCommandsAndEndsAtEOF(t *testing.T) {
	input, writer := io.Pipe()
	reader := StartCommandReader(input, discardLogger())

	go func() {
		writer.Write([]byte("\n   \n{\"command\":\"bogus\"}\nnot json\n{\"command\":\"retry\"}\n{\"command\":\"change_port\"}\n"))
	}()
	for _, want := range []ports.PortCommand{ports.CommandRetry, ports.CommandChangePort} {
		select {
		case got := <-reader.Commands():
			if got != want {
				t.Fatalf("command = %v, want %v", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %v delivered", want)
		}
	}
	select {
	case <-reader.Context().Done():
		t.Fatal("the reader ended before stdin closed")
	case <-time.After(50 * time.Millisecond):
	}

	writer.Close()
	select {
	case <-reader.Context().Done():
		if cause := context.Cause(reader.Context()); !errors.Is(cause, errStdinClosed) {
			t.Errorf("cause = %v, want errStdinClosed", cause)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reader did not end after stdin closed")
	}
}
