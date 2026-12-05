package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	woofx3config "github.com/wolfymaster/woofx3/common/config"
	"github.com/wolfymaster/woofx3/common/logging"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// mustResolve resolves a service as loadConfig would, with no variables set.
func mustResolve(t *testing.T, service Service) Service {
	t.Helper()
	resolved, err := resolveService(service, func(string) string { return "" })
	if err != nil {
		t.Fatalf("resolve %s: %v", service.Name, err)
	}
	return resolved
}

func TestAServiceIsLaunchedWithItsDeclaredArguments(t *testing.T) {
	service := Service{Name: "edge", Args: []string{"run", "--config", "Caddyfile.edge"}}

	got := serviceArgv("/app/caddy", service)

	want := []string{"/app/caddy", "run", "--config", "Caddyfile.edge"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv = %v, want %v", got, want)
	}
}

func TestAServiceWithoutArgumentsGetsOnlyItsPath(t *testing.T) {
	got := serviceArgv("/app/api", Service{Name: "api"})

	if !reflect.DeepEqual(got, []string{"/app/api"}) {
		t.Fatalf("argv = %v, want just the binary path", got)
	}
}

func TestAPrebuiltBinaryThatIsNotInstalledIsSkipped(t *testing.T) {
	baseDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(baseDir, "api"), []byte{}, 0o755); err != nil {
		t.Fatalf("write api: %v", err)
	}
	config := &Config{Services: []Service{
		{Name: "api", Type: "bun", Output: "api", Enabled: true},
		{Name: "edge", Type: "binary", Output: "caddy", Enabled: true},
		{Name: "off", Type: "bun", Output: "off", Enabled: false},
	}}

	got := servicesToRun(baseDir, config, discardLogger(), nil)

	names := make([]string, 0, len(got))
	for _, service := range got {
		names = append(names, service.Name)
	}
	if !reflect.DeepEqual(names, []string{"api"}) {
		t.Fatalf("services to run = %v, want [api]: an absent prebuilt binary is skipped", names)
	}
}

func TestAPrebuiltBinaryThatIsInstalledRuns(t *testing.T) {
	baseDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(baseDir, "caddy"), []byte{}, 0o755); err != nil {
		t.Fatalf("write caddy: %v", err)
	}
	config := &Config{Services: []Service{{Name: "edge", Type: "binary", Output: "caddy", Enabled: true}}}

	got := servicesToRun(baseDir, config, discardLogger(), nil)

	if len(got) != 1 || got[0].Name != "edge" {
		t.Fatalf("services to run = %v, want [edge]", got)
	}
}

// A service that takes a while to shut down, as db-proxy does while it
// flushes module storage, is waited for rather than killed mid-shutdown.
func TestStopAllWaitsForAServiceToExitAfterSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows cannot deliver SIGTERM")
	}
	directory := t.TempDir()
	marker := filepath.Join(directory, "exited-cleanly")
	trapped := filepath.Join(directory, "trapped")
	script := `trap 'sleep 1; touch "$0"; exit 0' TERM; touch "$1"; while true; do sleep 0.05; done`

	supervisor := NewSupervisor(t.TempDir(), discardLogger(), nil, childIO{})
	supervisor.AddService(mustResolve(t, Service{Name: "slow", Args: []string{"-c", script, marker, trapped}}))
	if err := supervisor.startServiceProcess(supervisor.services["slow"], "/bin/sh"); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitForFiles(t, trapped)

	started := time.Now()
	supervisor.StopAll()

	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("service was killed before it finished shutting down: %v", err)
	}
	if elapsed := time.Since(started); elapsed > stopGracePeriod/2 {
		t.Errorf("StopAll took %s for a service that exited in about 1s", elapsed)
	}
}

// A service that depends on another is still shutting down when it needs that
// other one: the one depended on must not be asked to stop until it is done.
func TestStopAllStopsDependentsBeforeWhatTheyDependOn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows cannot deliver SIGTERM")
	}
	directory := t.TempDir()
	dependentExited := filepath.Join(directory, "dependent-exited")
	stoppedInOrder := filepath.Join(directory, "stopped-in-order")
	dependentTrapped := filepath.Join(directory, "dependent-trapped")
	foundationTrapped := filepath.Join(directory, "foundation-trapped")
	dependentScript := `trap 'sleep 1; touch "$0"; exit 0' TERM; touch "$1"; while true; do sleep 0.05; done`
	// Records, at the moment it is asked to stop, whether the dependent had
	// already finished.
	foundationScript := `trap '[ -f "$0" ] && touch "$1"; exit 0' TERM; touch "$2"; while true; do sleep 0.05; done`

	supervisor := NewSupervisor(t.TempDir(), discardLogger(), nil, childIO{})
	supervisor.AddService(mustResolve(t, Service{
		Name: "foundation",
		Args: []string{"-c", foundationScript, dependentExited, stoppedInOrder, foundationTrapped},
	}))
	supervisor.AddService(mustResolve(t, Service{
		Name:         "dependent",
		Args:         []string{"-c", dependentScript, dependentExited, dependentTrapped},
		Dependencies: []string{"foundation"},
	}))
	for _, name := range []string{"foundation", "dependent"} {
		if err := supervisor.startServiceProcess(supervisor.services[name], "/bin/sh"); err != nil {
			t.Fatalf("start %s: %v", name, err)
		}
	}
	waitForFiles(t, dependentTrapped, foundationTrapped)

	started := time.Now()
	supervisor.StopAll()

	if _, err := os.Stat(stoppedInOrder); err != nil {
		t.Fatalf("the foundation was asked to stop before its dependent had exited: %v", err)
	}
	if elapsed := time.Since(started); elapsed > dependentStopPeriod {
		t.Errorf("StopAll took %s: it waited out the dependents' whole share although they exited in about 1s", elapsed)
	}
}

// fakeClock moves forward by whatever its sleepers ask for, so the
// supervisor's one-second polling runs in milliseconds. Every sleeper moves
// the same clock, so it only ever runs ahead; the tests assert what happens,
// and in which order, not exactly when.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	time.Sleep(time.Millisecond)
	return ctx.Err()
}

// fakeProcess runs until it is signalled or killed, or exits on its own when
// it was started that way, and then ends with result.
type fakeProcess struct {
	pid    int
	result processExit
	exited chan struct{}
	once   sync.Once
}

func (p *fakeProcess) Pid() int { return p.pid }

func (p *fakeProcess) RequestStop() error {
	p.exit()
	return nil
}

func (p *fakeProcess) Kill() error {
	p.exit()
	return nil
}

func (p *fakeProcess) Wait() (processExit, error) {
	<-p.exited
	return p.result, nil
}

func (p *fakeProcess) exit() {
	p.once.Do(func() { close(p.exited) })
}

// fakeProcesses starts fakeProcess values and remembers the order services
// were started in. A service named in exitOnStart exits as soon as it has
// started, with that result, as a run-once step does.
type fakeProcesses struct {
	mu          sync.Mutex
	nextPid     int
	started     []string
	attrs       map[string]*os.ProcAttr
	exitOnStart map[string]processExit
}

func (f *fakeProcesses) start(path string, argv []string, attr *os.ProcAttr) (serviceHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextPid++
	name := filepath.Base(path)
	f.started = append(f.started, name)
	if f.attrs == nil {
		f.attrs = make(map[string]*os.ProcAttr)
	}
	f.attrs[name] = attr
	process := &fakeProcess{pid: f.nextPid, result: processExit{description: "exit status 0", success: true}, exited: make(chan struct{})}
	if result, ok := f.exitOnStart[name]; ok {
		process.result = result
		process.exit()
	}
	return process, nil
}

func (f *fakeProcesses) startedServices() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.started...)
}

// syncBuffer is a bytes.Buffer safe to read while the supervisor writes.
type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) events(t *testing.T) []statusEvent {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var events []statusEvent
	for _, line := range strings.Split(strings.TrimSpace(b.buffer.String()), "\n") {
		if line == "" {
			continue
		}
		var event statusEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("status line %q is not JSON: %v", line, err)
		}
		events = append(events, event)
	}
	return events
}

// summary renders events as "event[:name:status]" for comparison.
func summary(events []statusEvent) []string {
	out := make([]string, 0, len(events))
	for _, event := range events {
		if event.Event == eventService {
			out = append(out, event.Event+":"+event.Name+":"+event.Status)
		} else {
			out = append(out, event.Event)
		}
	}
	return out
}

// waitForFiles waits until each path exists: a test service's signal that it
// has installed its stop handler.
func waitForFiles(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		waitFor(t, path, func() bool {
			_, err := os.Stat(path)
			return err == nil
		})
	}
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func hasEvent(events []statusEvent, kind string) bool {
	for _, event := range events {
		if event.Event == kind {
			return true
		}
	}
	return false
}

// newFakeSupervisor is a supervisor of fake processes on a fake clock, whose
// binaries exist so the start path is the real one.
func newFakeSupervisor(t *testing.T, services []Service, healthy func(endpoint string) bool) (*Supervisor, *fakeProcesses, *syncBuffer) {
	t.Helper()
	baseDir := t.TempDir()
	clock := newFakeClock()
	output := &syncBuffer{}
	reporter, err := newStatusReporter(supervisionOptions{statusToStdout: true}, output, clock, discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}
	processes := &fakeProcesses{}

	supervisor := NewSupervisor(baseDir, discardLogger(), reporter, childIO{})
	supervisor.clock = clock
	supervisor.startProcess = processes.start
	supervisor.checkHealth = func(_ context.Context, endpoint string) bool { return healthy(endpoint) }
	for _, service := range services {
		if err := os.WriteFile(filepath.Join(baseDir, binaryFileName(service)), []byte{}, 0o755); err != nil {
			t.Fatalf("write %s: %v", service.Name, err)
		}
		supervisor.AddService(mustResolve(t, service))
	}
	return supervisor, processes, output
}

func TestReadyIsReportedOnceEveryServiceIsHealthy(t *testing.T) {
	var checks atomic.Int32
	// The api's health endpoint fails a few times before it passes, as /ready
	// does until the services behind it are up.
	healthy := func(endpoint string) bool {
		if endpoint != "http://127.0.0.1:5050/ready" {
			t.Errorf("health checked at %q", endpoint)
		}
		return checks.Add(1) > 3
	}
	supervisor, processes, output := newFakeSupervisor(t, []Service{
		{Name: "bus", Output: "bus"},
		{Name: "api", Output: "api", Dependencies: []string{"bus"}, HealthEndpoint: "http://127.0.0.1:5050/ready"},
		{Name: "edge", Output: "edge", Dependencies: []string{"api"}},
	}, healthy)

	order, err := supervisor.GetStartupOrder()
	if err != nil {
		t.Fatalf("startup order: %v", err)
	}
	supervisor.StartInOrder(order)
	waitFor(t, "ready", func() bool { return hasEvent(output.events(t), eventReady) })

	supervisor.StopAll()
	supervisor.reporter.stopped()

	if got := processes.startedServices(); !reflect.DeepEqual(got, []string{"bus", "api", "edge"}) {
		t.Errorf("started %v, want dependency order", got)
	}
	got := summary(output.events(t))
	wantPrefix := []string{
		"service:bus:starting", "service:bus:healthy",
		"service:api:starting", "service:api:healthy",
		"service:edge:starting", "service:edge:healthy",
		"ready",
	}
	if len(got) < len(wantPrefix) || !reflect.DeepEqual(got[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("events = %v, want them to start with %v", got, wantPrefix)
	}
	rest := got[len(wantPrefix):]
	if rest[len(rest)-1] != eventStopped {
		t.Errorf("last event = %q, want stopped", rest[len(rest)-1])
	}
	stoppedServices := 0
	for _, event := range rest {
		if event == eventReady {
			t.Errorf("ready reported twice: %v", got)
		}
		if strings.HasSuffix(event, ":stopped") {
			stoppedServices++
		}
	}
	if stoppedServices != 3 {
		t.Errorf("events after ready = %v, want each service reported stopped", rest)
	}
}

func TestAServiceThatNeverPassesItsHealthCheckIsReportedUnhealthyAndTheEngineNeverReady(t *testing.T) {
	supervisor, processes, output := newFakeSupervisor(t, []Service{
		{Name: "api", Output: "api", HealthEndpoint: "http://127.0.0.1:5050/ready"},
	}, func(string) bool { return false })

	supervisor.StartInOrder([]string{"api"})
	waitFor(t, "unhealthy", func() bool {
		for _, event := range output.events(t) {
			if event.Event == eventService && event.Status == "unhealthy" {
				return true
			}
		}
		return false
	})
	supervisor.StopAll()

	events := output.events(t)
	if hasEvent(events, eventReady) {
		t.Errorf("ready reported for an unhealthy engine: %v", summary(events))
	}
	if got := processes.startedServices(); !reflect.DeepEqual(got, []string{"api"}) {
		t.Errorf("started %v", got)
	}
	unhealthyAt, startedAt := time.Time{}, time.Time{}
	for _, event := range events {
		at, err := time.Parse(time.RFC3339Nano, event.Time)
		if err != nil {
			t.Fatalf("event time %q: %v", event.Time, err)
		}
		switch event.Status {
		case "starting":
			startedAt = at
		case "unhealthy":
			unhealthyAt = at
		}
	}
	if waited := unhealthyAt.Sub(startedAt); waited <= defaultHealthTimeout {
		t.Errorf("reported unhealthy %s after starting, want after the %s timeout", waited, defaultHealthTimeout)
	}
}

func TestAServiceThatCannotStartIsReportedAsAnError(t *testing.T) {
	supervisor, _, output := newFakeSupervisor(t, []Service{{Name: "api", Output: "api"}}, func(string) bool { return true })
	supervisor.startProcess = func(string, []string, *os.ProcAttr) (serviceHandle, error) {
		return nil, errors.New("exec format error")
	}

	supervisor.StartInOrder([]string{"api"})
	waitFor(t, "error", func() bool { return hasEvent(output.events(t), eventError) })

	for _, event := range output.events(t) {
		if event.Event == eventError {
			if event.Name != "api" || !strings.Contains(event.Message, "exec format error") {
				t.Errorf("error event = %+v", event)
			}
		}
	}
}

func TestStatusLinesAreJSONWithTheEventTime(t *testing.T) {
	clock := newFakeClock()
	var output bytes.Buffer
	reporter, err := newStatusReporter(supervisionOptions{statusToStdout: true}, &output, clock, discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}

	reporter.service("api", StatusHealthy, 42, "")
	reporter.service("edge", StatusSkipped, 0, "prebuilt binary not installed")
	reporter.ready(nil)
	reporter.failure("", "services.json not found")
	reporter.stopped()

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
	statusFile := filepath.Join(t.TempDir(), "run", "status.jsonl")
	var stdout bytes.Buffer
	reporter, err := newStatusReporter(supervisionOptions{statusToStdout: true, statusFile: statusFile}, &stdout, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}

	reporter.ready(nil)
	reporter.Close()

	written, err := os.ReadFile(statusFile)
	if err != nil {
		t.Fatalf("read status file: %v", err)
	}
	if string(written) != stdout.String() || !strings.Contains(stdout.String(), `"event":"ready"`) {
		t.Errorf("status file %q, stdout %q: want the same ready line in both", written, stdout.String())
	}
}

func TestWithoutSupervisionOptionsNothingIsReported(t *testing.T) {
	reporter, err := newStatusReporter(supervisionOptions{}, os.Stdout, newFakeClock(), discardLogger())
	if err != nil || reporter != nil {
		t.Fatalf("reporter = %v, %v; want none", reporter, err)
	}
	// A nil reporter is what the supervisor holds then, and must be inert.
	reporter.service("api", StatusHealthy, 1, "")
	reporter.ready(nil)
	reporter.stopped()
	reporter.failure("api", "x")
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
		want supervisionOptions
	}{
		{name: "nothing set", want: supervisionOptions{}},
		{name: "stdout", env: map[string]string{statusModeEnv: "stdout-jsonl"}, want: supervisionOptions{statusToStdout: true}},
		{name: "file", args: []string{"--status-file", "/run/woofx3/status.jsonl"}, want: supervisionOptions{statusFile: "/run/woofx3/status.jsonl"}},
		{name: "stdin", args: []string{"--exit-on-stdin-eof"}, want: supervisionOptions{exitOnStdinEOF: true}},
		{
			name: "all",
			args: []string{"--status-file=status.jsonl", "--exit-on-stdin-eof"},
			env:  map[string]string{statusModeEnv: "stdout-jsonl"},
			want: supervisionOptions{statusToStdout: true, statusFile: "status.jsonl", exitOnStdinEOF: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseSupervisionOptions(tc.args, env(tc.env))
			if err != nil {
				t.Fatalf("parseSupervisionOptions: %v", err)
			}
			if got != tc.want {
				t.Errorf("options = %+v, want %+v", got, tc.want)
			}
		})
	}

	if _, err := parseSupervisionOptions(nil, env(map[string]string{statusModeEnv: "stdout"})); err == nil {
		t.Error("an unknown status mode was accepted")
	}
	if _, err := parseSupervisionOptions([]string{"--status"}, env(nil)); err == nil {
		t.Error("an unknown flag was accepted")
	}
}

func TestServicesShareTheOrchestratorStdioByDefault(t *testing.T) {
	supervisor := NewSupervisor(t.TempDir(), discardLogger(), nil, childIO{})

	files, closeFiles, err := supervisor.childFiles("api")
	if err != nil {
		t.Fatalf("childFiles: %v", err)
	}
	defer closeFiles()

	if !reflect.DeepEqual(files, []*os.File{os.Stdin, os.Stdout, os.Stderr}) {
		t.Errorf("files = %v, want the orchestrator's own stdio", files)
	}
}

func TestServiceOutputGoesToItsOwnFileWhenStdoutCarriesStatus(t *testing.T) {
	baseDir := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("WOOFX3_DATA_DIR", dataDir)
	t.Setenv("WOOFX3_LOG_DIR", "")
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer devNull.Close()

	// As main sets it up: the orchestrator's own log directory, which the
	// data directory relocates.
	supervisor := NewSupervisor(baseDir, discardLogger(), nil, childIO{
		stdin:           devNull,
		outputDirectory: logging.ResolveLogDirectory(filepath.Join(baseDir, "logs")),
	})

	files, closeFiles, err := supervisor.childFiles("api")
	if err != nil {
		t.Fatalf("childFiles: %v", err)
	}
	if _, err := files[1].WriteString("listening\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	closeFiles()

	if files[0] != devNull {
		t.Errorf("stdin = %v, want the null device", files[0])
	}
	if files[1] != files[2] {
		t.Errorf("stdout and stderr go to different files")
	}
	written, err := os.ReadFile(filepath.Join(dataDir, "logs", "api.output.log"))
	if err != nil {
		t.Fatalf("read service output: %v", err)
	}
	if string(written) != "listening\n" {
		t.Errorf("service output = %q", written)
	}
}

func TestDependentsStartOnceTheirDependencysHealthCheckTimesOut(t *testing.T) {
	supervisor, processes, output := newFakeSupervisor(t, []Service{
		{Name: "api", Output: "api", HealthEndpoint: "http://127.0.0.1:5050/ready"},
		{Name: "edge", Output: "edge", Dependencies: []string{"api"}},
	}, func(string) bool { return false })

	supervisor.StartInOrder([]string{"api", "edge"})
	waitFor(t, "edge to start", func() bool { return len(processes.startedServices()) == 2 })
	supervisor.StopAll()

	got := summary(output.events(t))
	unhealthy, edgeStarting := -1, -1
	for i, event := range got {
		switch event {
		case "service:api:unhealthy":
			unhealthy = i
		case "service:edge:starting":
			edgeStarting = i
		case eventReady:
			t.Errorf("ready reported although the api never passed its check: %v", got)
		}
	}
	if unhealthy < 0 || edgeStarting < unhealthy {
		t.Errorf("events = %v, want edge started only after the api's check timed out", got)
	}
}

func TestAnUnhealthyServiceThatRecoversMakesTheEngineReady(t *testing.T) {
	var recovered atomic.Bool
	supervisor, _, output := newFakeSupervisor(t, []Service{
		{Name: "api", Output: "api", HealthEndpoint: "http://127.0.0.1:5050/ready"},
	}, func(string) bool { return recovered.Load() })

	supervisor.StartInOrder([]string{"api"})
	waitFor(t, "unhealthy", func() bool {
		return slices.Contains(summary(output.events(t)), "service:api:unhealthy")
	})
	recovered.Store(true)
	waitFor(t, "ready", func() bool { return hasEvent(output.events(t), eventReady) })
	supervisor.StopAll()

	got := summary(output.events(t))
	want := []string{"service:api:starting", "service:api:unhealthy", "service:api:healthy", "ready"}
	if len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
		t.Errorf("events = %v, want them to start with %v", got, want)
	}
}

func TestResolveEndpoint(t *testing.T) {
	env := map[string]string{"WOOFX3_API_PORT": "6060", "EMPTY": ""}
	getenv := func(key string) string { return env[key] }

	cases := []struct {
		name     string
		endpoint string
		want     string
	}{
		{name: "literal", endpoint: "http://127.0.0.1:5050/ready", want: "http://127.0.0.1:5050/ready"},
		{name: "set variable beats its default", endpoint: "http://127.0.0.1:${WOOFX3_API_PORT:-5050}/ready", want: "http://127.0.0.1:6060/ready"},
		{name: "unset variable takes its default", endpoint: "http://127.0.0.1:${UNSET_PORT:-5050}/ready", want: "http://127.0.0.1:5050/ready"},
		{name: "empty variable takes its default", endpoint: "http://127.0.0.1:${EMPTY:-5050}/ready", want: "http://127.0.0.1:5050/ready"},
		{name: "set variable without a default", endpoint: "http://127.0.0.1:${WOOFX3_API_PORT}/ready", want: "http://127.0.0.1:6060/ready"},
		{name: "https", endpoint: "https://localhost/health", want: "https://localhost/health"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveEndpoint(tc.endpoint, getenv)
			if err != nil {
				t.Fatalf("resolveEndpoint(%q): %v", tc.endpoint, err)
			}
			if got != tc.want {
				t.Errorf("resolveEndpoint(%q) = %q, want %q", tc.endpoint, got, tc.want)
			}
		})
	}
}

func TestResolveEndpointRejectsAnEndpointThatCannotBeChecked(t *testing.T) {
	getenv := func(string) string { return "" }

	cases := []struct {
		name     string
		endpoint string
	}{
		{name: "unset variable without a default", endpoint: "http://127.0.0.1:${UNSET_PORT}/ready"},
		{name: "empty default", endpoint: "http://127.0.0.1:${UNSET_PORT:-}/ready"},
		{name: "not a URL", endpoint: "http://127.0.0.1:%zz/ready"},
		{name: "relative", endpoint: "/ready"},
		{name: "not http", endpoint: "tcp://127.0.0.1:5050"},
		{name: "no host", endpoint: "http:///ready"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := resolveEndpoint(tc.endpoint, getenv); err == nil {
				t.Errorf("resolveEndpoint(%q) = %q, want an error", tc.endpoint, got)
			}
		})
	}
}

func TestLoadConfigFailsOnAnEnabledServicesUnusableHealthEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.json")
	config := `{"services": [
		{"name": "api", "enabled": true, "output": "api", "health_endpoint": "http://127.0.0.1:${WOOFX3_API_PORT}/ready"}
	]}`
	if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	_, err := loadConfig(path, func(string) string { return "" })

	if err == nil || !strings.Contains(err.Error(), "WOOFX3_API_PORT") {
		t.Fatalf("loadConfig = %v, want an error naming the unset variable", err)
	}
}

func TestLoadConfigIgnoresADisabledServicesHealthEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.json")
	config := `{"services": [
		{"name": "extra", "enabled": false, "output": "extra", "health_endpoint": "http://127.0.0.1:${EXTRA_PORT}/ready"}
	]}`
	if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, err := loadConfig(path, func(string) string { return "" }); err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
}

// The shipped services.json is what the container and the release archives
// run: it must load, resolve its dependencies, and point each health check at
// the port its service listens on.
func TestShippedServicesJSONChecksWhereEachServiceListens(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want map[string]string
	}{
		// The defaults must match apiPort in build/config/.woofx3.json, the
		// default port in sceneManager/src/config.ts, HOST_DEFAULTS.port in
		// connectors/src/config/host.ts, and the edge's in
		// build/config/Caddyfile.edge.
		{
			name: "defaults",
			want: map[string]string{
				"api":          "http://127.0.0.1:5050/ready",
				"sceneManager": "http://127.0.0.1:9101/health",
				"connectors":   "http://127.0.0.1:9102/health",
			},
		},
		{
			name: "ports set",
			env: map[string]string{
				"WOOFX3_API_PORT":           "7070",
				"WOOFX3_SCENE_MANAGER_PORT": "7171",
				"WOOFX3_CONNECTORS_PORT":    "7272",
			},
			want: map[string]string{
				"api":          "http://127.0.0.1:7070/ready",
				"sceneManager": "http://127.0.0.1:7171/health",
				"connectors":   "http://127.0.0.1:7272/health",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config, err := loadConfig(filepath.Join("..", "config", "services.json"), func(key string) string { return tc.env[key] })
			if err != nil {
				t.Fatalf("load services.json: %v", err)
			}

			supervisor := NewSupervisor(t.TempDir(), discardLogger(), nil, childIO{})
			for _, service := range config.Services {
				if service.Enabled {
					supervisor.AddService(service)
				}
			}
			if _, err := supervisor.GetStartupOrder(); err != nil {
				t.Fatalf("startup order: %v", err)
			}

			for name, want := range tc.want {
				service, ok := supervisor.services[name]
				if !ok {
					t.Fatalf("services.json has no enabled %s", name)
				}
				if service.healthURL != want {
					t.Errorf("%s health endpoint = %q, want %q", name, service.healthURL, want)
				}
			}
		})
	}
}

func TestBinaryFileNameFollowsTheBuildTarget(t *testing.T) {
	// A Windows process without OS=Windows_NT in its environment, started by
	// a parent that cleared it, still runs the .exe services.
	t.Setenv("OS", "")

	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	tests := []struct {
		output string
		want   string
	}{
		{"woofx3.api", "woofx3.api" + suffix},
		{"woofx3.messagebus", "woofx3.messagebus" + suffix},
		{"woofx3.scenemanager", "woofx3.scenemanager" + suffix},
		{"caddy", "caddy" + suffix},
	}
	for _, tc := range tests {
		t.Run(tc.output, func(t *testing.T) {
			if got := binaryFileName(Service{Output: tc.output}); got != tc.want {
				t.Errorf("binaryFileName = %q, want %q on %s", got, tc.want, runtime.GOOS)
			}
		})
	}
}

// Service executables sort together in a listing, so each one carries the
// woofx3. prefix; caddy is third-party and keeps its own name.
func TestShippedServiceOutputsArePrefixedAndUnique(t *testing.T) {
	config, err := loadConfig(filepath.Join("..", "config", "services.json"), func(string) string { return "" })
	if err != nil {
		t.Fatalf("load services.json: %v", err)
	}

	seen := map[string]string{}
	for _, service := range config.Services {
		t.Run(service.Name, func(t *testing.T) {
			if service.Output != "caddy" && !strings.HasPrefix(service.Output, "woofx3.") {
				t.Errorf("output = %q, want the woofx3. prefix", service.Output)
			}
			if other, dup := seen[service.Output]; dup {
				t.Errorf("output %q is also the output of %s", service.Output, other)
			}
			seen[service.Output] = service.Name
		})
	}
}

// Status is written by the supervisor's goroutines while main closes the
// reporter on its way out; neither may see the other half done.
func TestTheStatusReporterCanBeClosedWhileEventsAreEmitted(t *testing.T) {
	reporter, err := newStatusReporter(supervisionOptions{statusToStdout: true}, &syncBuffer{}, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}

	var emitters sync.WaitGroup
	for range 4 {
		emitters.Add(1)
		go func() {
			defer emitters.Done()
			for range 100 {
				reporter.ready(nil)
			}
		}()
	}
	reporter.Close()
	emitters.Wait()
}

// The service loops and dependency waits poll forever while the engine runs;
// none of them may outlive StopAll.
func TestNoSupervisorGoroutineOutlivesStopAll(t *testing.T) {
	supervisor, _, _ := newFakeSupervisor(t, []Service{
		{Name: "api", Output: "api", HealthEndpoint: "http://127.0.0.1:5050/ready"},
		{Name: "edge", Output: "edge", Dependencies: []string{"api"}},
	}, func(string) bool { return false })

	supervisor.StartInOrder([]string{"api", "edge"})
	supervisor.StopAll()

	done := make(chan struct{})
	go func() {
		supervisor.goroutines.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("supervisor goroutines still running after StopAll returned")
	}
}

func TestAHealthCheckPassesOnlyOn200(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   bool
	}{
		{name: "ok", status: http.StatusOK, want: true},
		{name: "no content", status: http.StatusNoContent, want: false},
		{name: "unavailable", status: http.StatusServiceUnavailable, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			supervisor := NewSupervisor(t.TempDir(), discardLogger(), nil, childIO{})

			if got := supervisor.checkHealth(context.Background(), server.URL); got != tc.want {
				t.Errorf("check of a %d = %v, want %v", tc.status, got, tc.want)
			}
		})
	}
}

// StopAll cancels the supervisor's context; a check of a service that hangs
// must end with it rather than hold StopAll for the request timeout.
func TestAHealthCheckEndsWhenItsContextIsCancelled(t *testing.T) {
	release := make(chan struct{})
	arrived := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	supervisor := NewSupervisor(t.TempDir(), discardLogger(), nil, childIO{})
	ctx, cancel := context.WithCancel(context.Background())

	result := make(chan bool, 1)
	go func() { result <- supervisor.checkHealth(ctx, server.URL) }()
	<-arrived
	cancel()

	select {
	case healthy := <-result:
		if healthy {
			t.Error("a cancelled check passed")
		}
	case <-time.After(defaultSupervisorConfig().healthRequestTimeout / 2):
		t.Fatal("the check did not end when its context was cancelled")
	}
}

// lockCheckingWriter records whether the supervisor's lock was held each time
// a status line was written.
type lockCheckingWriter struct {
	syncBuffer
	supervisor *Supervisor
	unlocked   atomic.Int32
}

func (w *lockCheckingWriter) Write(p []byte) (int, error) {
	if w.supervisor.mu.TryLock() {
		w.supervisor.mu.Unlock()
		w.unlocked.Add(1)
	}
	return w.syncBuffer.Write(p)
}

// A service's status events must go out in the order its status changed. The
// exit of its process can change its status at any moment, so each event is
// written while the change it reports still holds the supervisor's lock.
func TestServiceStatusEventsAreWrittenUnderTheSupervisorLock(t *testing.T) {
	supervisor, _, _ := newFakeSupervisor(t, []Service{
		{Name: "api", Output: "api", HealthEndpoint: "http://127.0.0.1:5050/ready"},
	}, func(string) bool { return true })
	output := &lockCheckingWriter{supervisor: supervisor}
	reporter, err := newStatusReporter(supervisionOptions{statusToStdout: true}, output, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}
	supervisor.reporter = reporter

	supervisor.StartInOrder([]string{"api"})
	waitFor(t, "ready", func() bool { return hasEvent(output.events(t), eventReady) })
	supervisor.StopAll()

	if got := summary(output.events(t)); !reflect.DeepEqual(got, []string{"service:api:starting", "service:api:healthy", "ready", "service:api:stopped"}) {
		t.Fatalf("events = %v", got)
	}
	if n := output.unlocked.Load(); n != 0 {
		t.Fatalf("%d status events were written without the supervisor lock held", n)
	}
}

func TestHealthTimeoutDefaultsAndParses(t *testing.T) {
	cases := []struct {
		name    string
		timeout string
		want    time.Duration
	}{
		{name: "unset", want: defaultHealthTimeout},
		{name: "set", timeout: "90s", want: 90 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := resolveService(Service{Name: "api", HealthTimeout: tc.timeout}, func(string) string { return "" })
			if err != nil {
				t.Fatalf("resolveService: %v", err)
			}
			if resolved.healthTimeout != tc.want {
				t.Errorf("health timeout = %s, want %s", resolved.healthTimeout, tc.want)
			}
		})
	}
}

func TestAnInvalidHealthTimeoutIsRejected(t *testing.T) {
	for _, timeout := range []string{"90", "soon", "0s", "-5s"} {
		t.Run(timeout, func(t *testing.T) {
			if _, err := resolveService(Service{Name: "api", HealthTimeout: timeout}, func(string) string { return "" }); err == nil {
				t.Errorf("health_timeout %q was accepted", timeout)
			}
		})
	}
}

// First-run migrations and boot module installs can keep the api from ready
// for longer than the default; a service's own health_timeout is what holds.
func TestAServicesOwnHealthTimeoutGatesItsUnhealthyReport(t *testing.T) {
	supervisor, _, output := newFakeSupervisor(t, []Service{
		{Name: "api", Output: "api", HealthEndpoint: "http://127.0.0.1:5050/ready", HealthTimeout: "90s"},
	}, func(string) bool { return false })

	supervisor.StartInOrder([]string{"api"})
	waitFor(t, "unhealthy", func() bool {
		return slices.Contains(summary(output.events(t)), "service:api:unhealthy")
	})
	supervisor.StopAll()

	var startedAt, unhealthyAt time.Time
	for _, event := range output.events(t) {
		at, err := time.Parse(time.RFC3339Nano, event.Time)
		if err != nil {
			t.Fatalf("event time %q: %v", event.Time, err)
		}
		switch event.Status {
		case "starting":
			startedAt = at
		case "unhealthy":
			unhealthyAt = at
		}
	}
	if waited := unhealthyAt.Sub(startedAt); waited <= 90*time.Second {
		t.Errorf("reported unhealthy %s after starting, want after its 90s health_timeout", waited)
	}
}

// The api reads its port from WOOFX3_API_PORT or, failing that, apiPort in
// .woofx3.json; its health check must follow both.
func TestTheAPIsHealthCheckFollowsItsPortFromTheRuntimeConfig(t *testing.T) {
	cases := []struct {
		name    string
		envPort string
		want    string
	}{
		{name: "apiPort in .woofx3.json", want: "http://127.0.0.1:6061/ready"},
		{name: "WOOFX3_API_PORT beats the file", envPort: "7071", want: "http://127.0.0.1:7071/ready"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, ".woofx3.json"), []byte(`{"apiPort": "6061"}`), 0o644); err != nil {
				t.Fatalf("write config: %v", err)
			}
			t.Setenv("WOOFX3_ROOT", root)
			t.Setenv("WOOFX3_CONFIG", "")
			t.Setenv("WOOFX3_API_PORT", tc.envPort)

			sources, err := woofx3config.LoadSources(woofx3config.ResolveLocation(""))
			if err != nil {
				t.Fatalf("LoadSources: %v", err)
			}
			config, err := loadConfig(filepath.Join("..", "config", "services.json"), runtimeGetenv(sources, nil))
			if err != nil {
				t.Fatalf("load services.json: %v", err)
			}

			for _, service := range config.Services {
				if service.Name == "api" && service.healthURL != tc.want {
					t.Errorf("api health endpoint = %q, want %q", service.healthURL, tc.want)
				}
			}
		})
	}
}

// migrateAndDBProxy are a run-once step shaped like the shipped migrate entry
// and the service that waits for it.
func migrateAndDBProxy() []Service {
	return []Service{
		{Name: "migrate", Output: "migrate", Args: []string{"-cmd", "up"}, RunOnce: true},
		{Name: "db-proxy", Output: "db-proxy", Dependencies: []string{"migrate"}},
	}
}

func TestARunOnceStepCompletesBeforeItsDependentsStartAndCountsTowardsReady(t *testing.T) {
	supervisor, processes, output := newFakeSupervisor(t, migrateAndDBProxy(), func(string) bool { return true })
	processes.exitOnStart = map[string]processExit{"migrate": {description: "exit status 0", success: true}}

	order, err := supervisor.GetStartupOrder()
	if err != nil {
		t.Fatalf("startup order: %v", err)
	}
	supervisor.StartInOrder(order)
	waitFor(t, "ready", func() bool { return hasEvent(output.events(t), eventReady) })
	supervisor.StopAll()

	if got := processes.startedServices(); !reflect.DeepEqual(got, []string{"migrate", "db-proxy"}) {
		t.Errorf("started %v, want the migration once, then db-proxy", got)
	}
	got := summary(output.events(t))
	wantPrefix := []string{
		"service:migrate:starting", "service:migrate:completed",
		"service:db-proxy:starting", "service:db-proxy:healthy",
		"ready",
	}
	if len(got) < len(wantPrefix) || !reflect.DeepEqual(got[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("events = %v, want them to start with %v", got, wantPrefix)
	}
	for _, event := range got[len(wantPrefix):] {
		if strings.HasPrefix(event, "service:migrate:") {
			t.Errorf("the completed step was reported again while stopping: %v", got)
		}
	}
	select {
	case err := <-supervisor.RunOnceFailed():
		t.Errorf("a completed step was reported failed: %v", err)
	default:
	}
}

func TestAFailedRunOnceStepKeepsItsDependentsDownAndIsDelivered(t *testing.T) {
	supervisor, processes, output := newFakeSupervisor(t, migrateAndDBProxy(), func(string) bool { return true })
	processes.exitOnStart = map[string]processExit{"migrate": {description: "exit status 1"}}

	order, err := supervisor.GetStartupOrder()
	if err != nil {
		t.Fatalf("startup order: %v", err)
	}
	supervisor.StartInOrder(order)

	var failure error
	select {
	case failure = <-supervisor.RunOnceFailed():
	case <-time.After(5 * time.Second):
		t.Fatal("the failed step was never delivered")
	}
	if !strings.Contains(failure.Error(), "migrate") || !strings.Contains(failure.Error(), "exit status 1") {
		t.Errorf("failure = %q, want the step and how it exited", failure)
	}
	// db-proxy's dependency monitor polls on the fake clock; let that clock
	// run through rounds in which it could start db-proxy, were a stopped
	// step enough.
	failedAt := supervisor.clock.Now()
	waitFor(t, "the dependency monitor to poll", func() bool {
		return supervisor.clock.Now().Sub(failedAt) > 20*supervisor.config.pollInterval
	})
	supervisor.StopAll()

	if got := processes.startedServices(); !reflect.DeepEqual(got, []string{"migrate"}) {
		t.Errorf("started %v, want db-proxy held back", got)
	}
	events := output.events(t)
	if hasEvent(events, eventReady) {
		t.Errorf("ready reported after a failed step: %v", summary(events))
	}
	wantPrefix := []string{"service:migrate:starting", "service:migrate:stopped", "error"}
	if got := summary(events); len(got) < len(wantPrefix) || !reflect.DeepEqual(got[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("events = %v, want them to start with %v", got, wantPrefix)
	}
	if stopped := events[1]; stopped.Message != "exit status 1" {
		t.Errorf("stopped event = %+v, want how the step exited", stopped)
	}
	if failed := events[2]; failed.Name != "migrate" || !strings.Contains(failed.Message, "exit status 1") {
		t.Errorf("error event = %+v, want it about the step", failed)
	}
}

func TestARunOnceStepStoppedWithTheEngineIsNotAFailure(t *testing.T) {
	supervisor, processes, output := newFakeSupervisor(t, migrateAndDBProxy(), func(string) bool { return true })

	order, err := supervisor.GetStartupOrder()
	if err != nil {
		t.Fatalf("startup order: %v", err)
	}
	supervisor.StartInOrder(order)
	waitFor(t, "the step to start", func() bool { return len(processes.startedServices()) == 1 })
	supervisor.StopAll()

	select {
	case err := <-supervisor.RunOnceFailed():
		t.Errorf("a step stopped with the engine was reported failed: %v", err)
	default:
	}
	if hasEvent(output.events(t), eventError) {
		t.Errorf("events = %v, want no error", summary(output.events(t)))
	}
}

func TestResolveServiceRefusesAHealthCheckOnARunOnceStep(t *testing.T) {
	cases := []Service{
		{Name: "migrate", RunOnce: true, HealthEndpoint: "http://127.0.0.1:1/health"},
		{Name: "migrate", RunOnce: true, HealthTimeout: "90s"},
	}
	for _, service := range cases {
		if _, err := resolveService(service, func(string) string { return "" }); err == nil {
			t.Errorf("resolveService(%+v) = nil error, want a refusal", service)
		}
	}
}

// Every way of running the shipped services.json (the image, the release
// archives, a desktop shell) must migrate before db-proxy, the only service
// that opens the database, starts.
func TestShippedServicesJSONMigratesBeforeDBProxyStarts(t *testing.T) {
	config, err := loadConfig(filepath.Join("..", "config", "services.json"), func(string) string { return "" })
	if err != nil {
		t.Fatalf("load services.json: %v", err)
	}
	supervisor := NewSupervisor(t.TempDir(), discardLogger(), nil, childIO{})
	for _, service := range config.Services {
		if service.Enabled {
			supervisor.AddService(service)
		}
	}

	migrate, ok := supervisor.services["migrate"]
	if !ok {
		t.Fatal("services.json has no enabled migrate step")
	}
	if !migrate.Service.RunOnce || !reflect.DeepEqual(migrate.Service.Args, []string{"-cmd", "up"}) {
		t.Errorf("migrate = %+v, want a run_once step running -cmd up", migrate.Service)
	}
	if deps := supervisor.services["db-proxy"].Service.Dependencies; !slices.Contains(deps, "migrate") {
		t.Errorf("db-proxy depends on %v, want migrate among them", deps)
	}
	order, err := supervisor.GetStartupOrder()
	if err != nil {
		t.Fatalf("startup order: %v", err)
	}
	if slices.Index(order, "migrate") > slices.Index(order, "db-proxy") {
		t.Errorf("startup order %v starts db-proxy before migrate", order)
	}
}

// A step that cannot be started is never tried again, and its dependents wait
// for it: it must fail the engine as a step that exits non-zero does, not
// leave it waiting forever.
func TestARunOnceStepThatCannotStartIsDelivered(t *testing.T) {
	supervisor, processes, output := newFakeSupervisor(t, migrateAndDBProxy(), func(string) bool { return true })
	if err := os.Remove(filepath.Join(supervisor.baseDir, binaryFileName(Service{Output: "migrate"}))); err != nil {
		t.Fatalf("remove the step's binary: %v", err)
	}

	order, err := supervisor.GetStartupOrder()
	if err != nil {
		t.Fatalf("startup order: %v", err)
	}
	supervisor.StartInOrder(order)

	select {
	case failure := <-supervisor.RunOnceFailed():
		if !strings.Contains(failure.Error(), "migrate") || !strings.Contains(failure.Error(), "binary not found") {
			t.Errorf("failure = %q, want the step and why it did not start", failure)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("a step that could not start was never delivered; events %v", summary(output.events(t)))
	}
	supervisor.StopAll()

	if got := processes.startedServices(); len(got) != 0 {
		t.Errorf("started %v, want nothing", got)
	}
	events := output.events(t)
	if len(events) == 0 || events[0].Event != eventError || events[0].Name != "migrate" {
		t.Errorf("events = %v, want an error about the step", summary(events))
	}
}

func TestTheReadyEventCarriesThePorts(t *testing.T) {
	var output bytes.Buffer
	reporter, err := newStatusReporter(supervisionOptions{statusToStdout: true}, &output, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}

	reporter.ready(&ResolvedPorts{API: 1, Barkloader: 2, DBProxy: 3, MessagebusTCP: 4, MessagebusWebSocket: 5, SceneManager: 6, Connectors: 7})

	want := `{"event":"ready","time":"2026-01-02T03:04:05Z","ports":{"api":1,"barkloader":2,"dbProxy":3,"messagebusTcp":4,"messagebusWebSocket":5,"sceneManager":6,"connectors":7}}` + "\n"
	if output.String() != want {
		t.Errorf("ready line:\n%s\nwant:\n%s", output.String(), want)
	}
}

// Every service fails at startup naming a missing port or URL key, so each
// one must inherit all of them, next to the secrets.
func TestEveryServiceInheritsTheResolvedPortsAndReportsThemWhenReady(t *testing.T) {
	resolution, err := ResolvePorts(lookupOf(nil), loopbackOpener{}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	secrets := map[string]string{"WOOFX3_BARKLOADER_KEY": "secret"}
	envOverrides, err := mergeEnvOverrides(secrets, resolution.Env)
	if err != nil {
		t.Fatalf("mergeEnvOverrides: %v", err)
	}
	supervisor, processes, output := newFakeSupervisor(t, []Service{
		{Name: "api", Output: "api"},
		{Name: "sceneManager", Output: "sceneManager"},
	}, func(string) bool { return true })
	supervisor.childIO = childIO{envOverrides: envOverrides, ports: &resolution.Ports}

	supervisor.StartInOrder([]string{"api", "sceneManager"})
	waitFor(t, "ready", func() bool { return hasEvent(output.events(t), eventReady) })
	supervisor.StopAll()

	want := make(map[string]string, len(envOverrides))
	for key, value := range envOverrides {
		want[key] = key + "=" + value
	}
	processes.mu.Lock()
	defer processes.mu.Unlock()
	for _, name := range []string{"api", "sceneManager"} {
		env := processes.attrs[name].Env
		for key, entry := range want {
			if !slices.Contains(env, entry) {
				t.Errorf("%s does not inherit %s", name, key)
			}
		}
	}
	for _, event := range output.events(t) {
		if event.Event == eventReady && (event.Ports == nil || *event.Ports != resolution.Ports) {
			t.Errorf("ready ports = %+v, want %+v", event.Ports, resolution.Ports)
		}
	}
}

func TestMergeEnvOverridesRefusesAKeySetTwice(t *testing.T) {
	_, err := mergeEnvOverrides(map[string]string{"WOOFX3_API_PORT": "1"}, map[string]string{"WOOFX3_API_PORT": "2"})
	if err == nil || !strings.Contains(err.Error(), "WOOFX3_API_PORT") {
		t.Errorf("err = %v, want one naming WOOFX3_API_PORT", err)
	}
}

// With no port configured anywhere, the api's health check must follow the
// port the orchestrator picked for it, not the fallback in services.json.
func TestTheAPIsHealthCheckFollowsAResolvedPort(t *testing.T) {
	t.Setenv("WOOFX3_ROOT", t.TempDir())
	t.Setenv("WOOFX3_CONFIG", "")
	for _, spec := range servicePortSpecs() {
		t.Setenv(spec.Key, "")
	}

	sources, err := woofx3config.LoadSources(woofx3config.ResolveLocation(""))
	if err != nil {
		t.Fatalf("LoadSources: %v", err)
	}
	resolution, err := ResolvePorts(runtimeGetenv(sources, nil), loopbackOpener{}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	config, err := loadConfig(filepath.Join("..", "config", "services.json"), runtimeGetenv(sources, resolution.Env))
	if err != nil {
		t.Fatalf("load services.json: %v", err)
	}

	want := "http://127.0.0.1:" + resolution.Env[keyAPIPort] + "/ready"
	for _, service := range config.Services {
		if service.Name == "api" && service.healthURL != want {
			t.Errorf("api health endpoint = %q, want %q", service.healthURL, want)
		}
	}
}

func TestPortStatusEventsMatchTheProtocol(t *testing.T) {
	var output bytes.Buffer
	reporter, err := newStatusReporter(supervisionOptions{statusToStdout: true}, &output, newFakeClock(), discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}
	persisted := PortDiagnosis{
		Service: "sceneManager", Port: 9101, Error: "Only one usage of each socket address is normally permitted.",
		ErrorCode: 10048, Source: SourcePersisted, Key: keySceneManagerPort, Process: &PortProcess{Name: "chrome.exe", PID: 1234},
	}
	reserved := PortDiagnosis{
		Service: "api", Port: 50010, Error: "An attempt was made to access a socket in a way forbidden by its access permissions.",
		ErrorCode: 10013, Source: SourceDotenv, Key: keyAPIPort, Reserved: true,
	}

	reporter.needsDecision(persisted, []PortCommand{CommandRetry, CommandChangePort})
	reporter.needsDecision(reserved, []PortCommand{CommandRetry})
	reporter.portChanged("sceneManager", 9101, 43211)
	reporter.conflictCleared()
	reporter.portFailure("Failed to claim the service ports", reserved)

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

func TestPortCommandText(t *testing.T) {
	tests := []struct {
		text    string
		want    PortCommand
		wantErr error
	}{
		{text: "retry", want: CommandRetry},
		{text: "change_port", want: CommandChangePort},
		{text: "Retry", wantErr: errUnknownPortCommand},
		{text: "", wantErr: errUnknownPortCommand},
	}
	for _, test := range tests {
		t.Run(test.text, func(t *testing.T) {
			var got PortCommand
			err := got.UnmarshalText([]byte(test.text))
			if !errors.Is(err, test.wantErr) || got != test.want {
				t.Fatalf("UnmarshalText(%q) = %v, %v; want %v, %v", test.text, got, err, test.want, test.wantErr)
			}
			if err != nil {
				return
			}
			text, err := got.MarshalText()
			if err != nil || string(text) != test.text {
				t.Errorf("MarshalText = %q, %v; want %q", text, err, test.text)
			}
		})
	}
}

func TestPinSourceFollowsTheConfigPrecedence(t *testing.T) {
	tests := []struct {
		name    string
		sources woofx3config.Sources
		want    PortSource
	}{
		{
			name: "environment over everything",
			sources: woofx3config.Sources{Process: map[string]string{keyAPIPort: "1"}, Dotenv: map[string]string{keyAPIPort: "2"},
				File: map[string]string{keyAPIPort: "3"}},
			want: SourceEnv,
		},
		{
			name:    "a blank variable does not count",
			sources: woofx3config.Sources{Process: map[string]string{keyAPIPort: " "}, Dotenv: map[string]string{keyAPIPort: "2"}},
			want:    SourceDotenv,
		},
		{name: "file", sources: woofx3config.Sources{File: map[string]string{keyAPIPort: "3"}}, want: SourceFile},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pinSource(test.sources, keyAPIPort); got != test.want {
				t.Errorf("pinSource = %v, want %v", got, test.want)
			}
		})
	}
}
