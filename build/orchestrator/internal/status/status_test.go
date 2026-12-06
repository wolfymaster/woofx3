package status

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"orchestrator/internal/ports"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeClock stands still at a fixed time, so status lines carry a known one.
type fakeClock struct{}

func newFakeClock() fakeClock {
	return fakeClock{}
}

func (fakeClock) Now() time.Time {
	return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
}

func (fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	return ctx.Err()
}

// syncBuffer is a bytes.Buffer safe to write from several goroutines.
type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func TestStatusLinesAreJSONWithTheEventTime(t *testing.T) {
	clock := newFakeClock()
	var output bytes.Buffer
	reporter, err := NewReporter(Options{StatusToStdout: true}, &output, clock, discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}

	reporter.Service("api", "healthy", 42, "")
	reporter.Service("edge", "skipped", 0, "prebuilt binary not installed")
	reporter.Ready(nil)
	reporter.Failure("", "services.json not found")
	reporter.Stopped()

	want := strings.Join([]string{
		`{"event":"service","time":"2026-01-02T03:04:05Z","name":"api","status":"healthy","pid":42}`,
		`{"event":"service","time":"2026-01-02T03:04:05Z","name":"edge","status":"skipped","message":"prebuilt binary not installed"}`,
		`{"event":"ready","time":"2026-01-02T03:04:05Z"}`,
		`{"event":"error","time":"2026-01-02T03:04:05Z","message":"services.json not found"}`,
		`{"event":"stopped","time":"2026-01-02T03:04:05Z"}`,
	}, "\n") + "\n"
	if output.String() != want {
		t.Errorf("status output:\n%s\nwant:\n%s", output.String(), want)
	}
}

func TestStatusGoesToBothStdoutAndTheStatusFile(t *testing.T) {
	StatusFile := filepath.Join(t.TempDir(), "run", "status.jsonl")
	var stdout bytes.Buffer
	reporter, err := NewReporter(Options{StatusToStdout: true, StatusFile: StatusFile}, &stdout, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}

	reporter.Ready(nil)
	reporter.Close()

	written, err := os.ReadFile(StatusFile)
	if err != nil {
		t.Fatalf("read status file: %v", err)
	}
	if string(written) != stdout.String() || !strings.Contains(stdout.String(), `"event":"ready"`) {
		t.Errorf("status file %q, stdout %q: want the same ready line in both", written, stdout.String())
	}
}

func TestWithoutSupervisionOptionsNothingIsReported(t *testing.T) {
	reporter, err := NewReporter(Options{}, os.Stdout, newFakeClock(), discardLogger())
	if err != nil || reporter != nil {
		t.Fatalf("reporter = %v, %v; want none", reporter, err)
	}
	// A nil reporter is what the supervisor holds then, and must be inert.
	reporter.Service("api", "healthy", 1, "")
	reporter.Ready(nil)
	reporter.Stopped()
	reporter.Failure("api", "x")
	reporter.Close()
}

func TestParseSupervisionOptions(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}

	cases := []struct {
		name string
		args []string
		env  map[string]string
		want Options
	}{
		{name: "nothing set", want: Options{}},
		{name: "stdout", env: map[string]string{statusModeEnv: "stdout-jsonl"}, want: Options{StatusToStdout: true}},
		{name: "file", args: []string{"--status-file", "/run/woofx3/status.jsonl"}, want: Options{StatusFile: "/run/woofx3/status.jsonl"}},
		{name: "stdin", args: []string{"--exit-on-stdin-eof"}, want: Options{ExitOnStdinEOF: true}},
		{
			name: "all",
			args: []string{"--status-file=status.jsonl", "--exit-on-stdin-eof"},
			env:  map[string]string{statusModeEnv: "stdout-jsonl"},
			want: Options{StatusToStdout: true, StatusFile: "status.jsonl", ExitOnStdinEOF: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseOptions(tc.args, env(tc.env))
			if err != nil {
				t.Fatalf("ParseOptions: %v", err)
			}
			if got != tc.want {
				t.Errorf("options = %+v, want %+v", got, tc.want)
			}
		})
	}

	if _, err := ParseOptions(nil, env(map[string]string{statusModeEnv: "stdout"})); err == nil {
		t.Error("an unknown status mode was accepted")
	}
	if _, err := ParseOptions([]string{"--status"}, env(nil)); err == nil {
		t.Error("an unknown flag was accepted")
	}
}

// Status is written by the supervisor's goroutines while main closes the
// reporter on its way out; neither may see the other half done.
func TestTheStatusReporterCanBeClosedWhileEventsAreEmitted(t *testing.T) {
	reporter, err := NewReporter(Options{StatusToStdout: true}, &syncBuffer{}, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}

	var emitters sync.WaitGroup
	for range 4 {
		emitters.Add(1)
		go func() {
			defer emitters.Done()
			for range 100 {
				reporter.Ready(nil)
			}
		}()
	}
	reporter.Close()
	emitters.Wait()
}

func TestTheReadyEventCarriesThePorts(t *testing.T) {
	var output bytes.Buffer
	reporter, err := NewReporter(Options{StatusToStdout: true}, &output, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}

	reporter.Ready(&ports.ResolvedPorts{API: 1, Barkloader: 2, DBProxy: 3, MessagebusTCP: 4, MessagebusWebSocket: 5, SceneManager: 6, Connectors: 7})

	want := `{"event":"ready","time":"2026-01-02T03:04:05Z","ports":{"api":1,"barkloader":2,"dbProxy":3,"messagebusTcp":4,"messagebusWebSocket":5,"sceneManager":6,"connectors":7}}` + "\n"
	if output.String() != want {
		t.Errorf("ready line:\n%s\nwant:\n%s", output.String(), want)
	}
}

func TestPortStatusEventsMatchTheProtocol(t *testing.T) {
	var output bytes.Buffer
	reporter, err := NewReporter(Options{StatusToStdout: true}, &output, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}
	persisted := ports.PortDiagnosis{
		Service: "sceneManager", Port: 9101, Error: "Only one usage of each socket address is normally permitted.",
		ErrorCode: 10048, Source: ports.SourcePersisted, Key: "WOOFX3_SCENE_MANAGER_PORT", Process: &ports.PortProcess{Name: "chrome.exe", PID: 1234},
	}
	reserved := ports.PortDiagnosis{
		Service: "api", Port: 50010, Error: "An attempt was made to access a socket in a way forbidden by its access permissions.",
		ErrorCode: 10013, Source: ports.SourceDotenv, Key: "WOOFX3_API_PORT", Reserved: true,
	}

	reporter.NeedsDecision(persisted, []ports.PortCommand{ports.CommandRetry, ports.CommandChangePort})
	reporter.NeedsDecision(reserved, []ports.PortCommand{ports.CommandRetry})
	reporter.PortChanged("sceneManager", 9101, 43211)
	reporter.ConflictCleared()
	reporter.PortFailure("Failed to claim the service ports", reserved)

	want := strings.Join([]string{
		`{"event":"needs_decision","time":"2026-01-02T03:04:05Z","service":"sceneManager","port":9101,` +
			`"error":"Only one usage of each socket address is normally permitted.","errorCode":10048,"source":"persisted",` +
			`"key":"WOOFX3_SCENE_MANAGER_PORT","process":{"name":"chrome.exe","pid":1234},"reserved":false,"commands":["retry","change_port"]}`,
		`{"event":"needs_decision","time":"2026-01-02T03:04:05Z","service":"api","port":50010,` +
			`"error":"An attempt was made to access a socket in a way forbidden by its access permissions.","errorCode":10013,"source":"dotenv",` +
			`"key":"WOOFX3_API_PORT","process":null,"reserved":true,"commands":["retry"]}`,
		`{"event":"port_changed","time":"2026-01-02T03:04:05Z","service":"sceneManager","oldPort":9101,"newPort":43211}`,
		`{"event":"conflict_cleared","time":"2026-01-02T03:04:05Z"}`,
		`{"event":"error","time":"2026-01-02T03:04:05Z","message":"Failed to claim the service ports","service":"api","port":50010,` +
			`"error":"An attempt was made to access a socket in a way forbidden by its access permissions.","errorCode":10013,"source":"dotenv",` +
			`"key":"WOOFX3_API_PORT","process":null,"reserved":true}`,
	}, "\n") + "\n"
	if output.String() != want {
		t.Errorf("status output:\n%s\nwant:\n%s", output.String(), want)
	}
}
