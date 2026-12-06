package ports_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"orchestrator/internal/clock"
	"orchestrator/internal/ports"
	"orchestrator/internal/status"
)

// These tests report through the real status reporter, and internal/status
// imports this package, so they cannot be internal tests.

// claimHarness runs ClaimHeld against a real loopback port held by a test
// listener, reporting into a buffer.
type claimHarness struct {
	resolution ports.PortResolution
	store      *savedPortStore
	output     *syncBuffer
	claim      *ports.PortClaim
	taken      net.Listener
}

func newClaimHarness(t *testing.T, origin ports.PortOrigin) *claimHarness {
	t.Helper()
	taken := listenLoopback(t)
	port := listenerPort(taken)
	store := &savedPortStore{}
	lookup := map[string]string{}
	if origin == ports.PortPersisted {
		store.port, store.found = port, true
	} else {
		lookup[apiPortKey] = strconv.Itoa(port)
	}
	resolution, err := ports.ResolvePorts(lookupOf(lookup), ports.LoopbackOpener{}, store)
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	output := &syncBuffer{}
	reporter, err := status.NewReporter(status.Options{StatusToStdout: true}, output, clock.System{}, discardLogger())
	if err != nil {
		t.Fatalf("reporter: %v", err)
	}
	finder := ownerFinder{owner: ports.PortOwner{Process: &ports.PortProcess{Name: "obs", PID: 4242}}}
	claim := ports.NewPortClaim(ports.LoopbackOpener{}, finder, store, reporter, discardLogger(), func(string) ports.PortSource { return ports.SourceDotenv })
	return &claimHarness{resolution: resolution, store: store, output: output, claim: claim, taken: taken}
}

// events returns the status lines written so far, decoded.
func (h *claimHarness) events(t *testing.T) []map[string]any {
	t.Helper()
	h.output.mu.Lock()
	text := h.output.buffer.String()
	h.output.mu.Unlock()
	var events []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if line == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("status line %q: %v", line, err)
		}
		events = append(events, event)
	}
	return events
}

// waitForEvents waits until count status lines have been written.
func (h *claimHarness) waitForEvents(t *testing.T, count int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(h.events(t)) < count {
		if time.Now().After(deadline) {
			t.Fatalf("waited for %d events, have %v", count, h.events(t))
		}
		time.Sleep(time.Millisecond)
	}
}

// syncBuffer is a bytes.Buffer safe to read while the claim writes.
type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// The configuration keys of the ports the claims below hold.
const (
	apiPortKey          = "WOOFX3_API_PORT"
	sceneManagerPortKey = "WOOFX3_SCENE_MANAGER_PORT"
)

// savedPortStore is a ports.BrowserSourcePortStore in memory.
type savedPortStore struct {
	port  int
	found bool
}

func (s *savedPortStore) Load() (int, bool, error) { return s.port, s.found, nil }

func (s *savedPortStore) Save(port int) error {
	s.port = port
	s.found = true
	return nil
}

// ownerFinder reports owner for every port.
type ownerFinder struct {
	owner ports.PortOwner
}

func (f ownerFinder) FindOwner(context.Context, int) (ports.PortOwner, error) {
	return f.owner, nil
}

func lookupOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// listenLoopback holds a loopback port for the rest of the test.
func listenLoopback(t *testing.T) net.Listener {
	t.Helper()
	listener, err := ports.LoopbackOpener{}.Listen(0)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func listenerPort(listener net.Listener) int {
	return listener.Addr().(*net.TCPAddr).Port
}

func eventNames(events []map[string]any) []string {
	var names []string
	for _, event := range events {
		names = append(names, event["event"].(string))
	}
	return names
}

// claimStep is what the supervisor does next: once events status lines are
// out, free the port when release is set, then send command, or close stdin
// when command is zero.
type claimStep struct {
	events  int
	release bool
	command ports.PortCommand
}

func TestClaimHeldHoldsForTheSupervisorsDecision(t *testing.T) {
	tests := []struct {
		name       string
		origin     ports.PortOrigin
		steps      []claimStep
		wantErr    error
		wantEvents []string
		wantMoved  bool
	}{
		{
			name:       "retry fails then succeeds once the port is free",
			origin:     ports.PortPinned,
			steps:      []claimStep{{events: 1, command: ports.CommandRetry}, {events: 2, release: true, command: ports.CommandRetry}},
			wantEvents: []string{status.EventNeedsDecision, status.EventNeedsDecision, status.EventConflictCleared},
		},
		{
			name:       "change_port moves the saved browser source port",
			origin:     ports.PortPersisted,
			steps:      []claimStep{{events: 1, command: ports.CommandChangePort}},
			wantEvents: []string{status.EventNeedsDecision, status.EventPortChanged, status.EventConflictCleared},
			wantMoved:  true,
		},
		{
			name:       "change_port on a pinned port is ignored",
			origin:     ports.PortPinned,
			steps:      []claimStep{{events: 1, command: ports.CommandChangePort}, {events: 1, release: true, command: ports.CommandRetry}},
			wantEvents: []string{status.EventNeedsDecision, status.EventConflictCleared},
		},
		{
			name:       "stdin closing while holding stops the claim",
			origin:     ports.PortPersisted,
			steps:      []claimStep{{events: 1, command: ports.CommandRetry}, {events: 2}},
			wantErr:    ports.ErrStoppedWhileHolding,
			wantEvents: []string{status.EventNeedsDecision, status.EventNeedsDecision},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			h := newClaimHarness(t, test.origin)
			heldPort := listenerPort(h.taken)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			commands := make(chan ports.PortCommand)
			result := make(chan error, 1)
			go func() { result <- h.claim.ClaimHeld(ctx, &h.resolution, commands) }()

			for _, step := range test.steps {
				h.waitForEvents(t, step.events)
				if step.release {
					if err := h.taken.Close(); err != nil {
						t.Fatalf("release: %v", err)
					}
				}
				if step.command == 0 {
					cancel()
					continue
				}
				select {
				case commands <- step.command:
				case err := <-result:
					t.Fatalf("ClaimHeld returned %v before taking every command", err)
				case <-time.After(5 * time.Second):
					t.Fatal("ClaimHeld stopped taking commands")
				}
			}

			select {
			case err := <-result:
				if !errors.Is(err, test.wantErr) {
					t.Fatalf("ClaimHeld = %v, want %v", err, test.wantErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("ClaimHeld did not return")
			}

			events := h.events(t)
			if got := eventNames(events); strings.Join(got, ",") != strings.Join(test.wantEvents, ",") {
				t.Fatalf("events = %v, want %v", got, test.wantEvents)
			}
			first := events[0]
			wantCommands := "retry"
			if test.origin == ports.PortPersisted {
				wantCommands = "retry,change_port"
			}
			var offered []string
			for _, command := range first["commands"].([]any) {
				offered = append(offered, command.(string))
			}
			if strings.Join(offered, ",") != wantCommands {
				t.Errorf("commands = %v, want %s", offered, wantCommands)
			}
			if first["port"] != float64(heldPort) || first["error"] == "" || first["reserved"] != false {
				t.Errorf("needs_decision = %v", first)
			}
			if process, _ := first["process"].(map[string]any); process["name"] != "obs" || process["pid"] != float64(4242) {
				t.Errorf("process = %v", first["process"])
			}

			if !test.wantMoved {
				return
			}
			changed := events[1]
			newPort := h.resolution.Ports.SceneManager
			if changed["service"] != "sceneManager" || changed["oldPort"] != float64(heldPort) || changed["newPort"] != float64(newPort) {
				t.Errorf("port_changed = %v, want sceneManager %d -> %d", changed, heldPort, newPort)
			}
			if newPort == heldPort || h.store.port != newPort {
				t.Errorf("saved port %d, resolved %d, held %d", h.store.port, newPort, heldPort)
			}
			if h.resolution.Env[sceneManagerPortKey] != strconv.Itoa(newPort) ||
				h.resolution.Env["WOOFX3_SCENE_MANAGER_URL"] != "http://127.0.0.1:"+strconv.Itoa(newPort) {
				t.Errorf("env not moved: %v", h.resolution.Env)
			}
			if held := h.resolution.HeldFrom(ports.PortPersisted); len(held) != 1 || held[0].Port != newPort {
				t.Errorf("held = %v, want the new port", held)
			}
		})
	}
}

func TestClaimHeldNeedsAPinnedAndTheSavedPortSettledOneAtATime(t *testing.T) {
	h := newClaimHarness(t, ports.PortPersisted)
	pinned := listenLoopback(t)
	resolution, err := ports.ResolvePorts(lookupOf(map[string]string{apiPortKey: strconv.Itoa(listenerPort(pinned))}), ports.LoopbackOpener{}, h.store)
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	h.resolution = resolution

	commands := make(chan ports.PortCommand)
	result := make(chan error, 1)
	go func() { result <- h.claim.ClaimHeld(context.Background(), &h.resolution, commands) }()
	h.waitForEvents(t, 1)
	if err := pinned.Close(); err != nil {
		t.Fatalf("release: %v", err)
	}
	commands <- ports.CommandRetry
	commands <- ports.CommandChangePort
	if err := <-result; err != nil {
		t.Fatalf("ClaimHeld: %v", err)
	}

	events := h.events(t)
	want := []string{status.EventNeedsDecision, status.EventNeedsDecision, status.EventPortChanged, status.EventConflictCleared}
	if got := eventNames(events); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if events[0]["service"] != "api" || events[0]["source"] != "dotenv" || events[0]["key"] != apiPortKey {
		t.Errorf("first hold = %v, want the pinned api port", events[0])
	}
	if events[1]["service"] != "sceneManager" || events[1]["source"] != "persisted" {
		t.Errorf("second hold = %v, want the saved browser source port", events[1])
	}
}

func TestClaimHeldWithoutASupervisorFailsWithTheDiagnosis(t *testing.T) {
	h := newClaimHarness(t, ports.PortPinned)
	port := listenerPort(h.taken)

	err := h.claim.ClaimHeld(context.Background(), &h.resolution, nil)
	var conflict *ports.PortConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("ClaimHeld = %v, want a PortConflictError", err)
	}
	got := conflict.Diagnosis
	if got.Service != "api" || got.Port != port || got.Key != apiPortKey || got.Source != ports.SourceDotenv || got.Error == "" {
		t.Errorf("diagnosis = %+v", got)
	}
	for _, want := range []string{"api", strconv.Itoa(port), apiPortKey, got.Error, "obs (pid 4242)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("exit message %q does not name %q", err, want)
		}
	}
	if events := h.events(t); len(events) != 0 {
		t.Errorf("a claim without a supervisor reported %v; the failure is reported on exit", events)
	}
}

func TestClaimHeldPassesFreePortsWithoutEvents(t *testing.T) {
	h := newClaimHarness(t, ports.PortPinned)
	if err := h.taken.Close(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := h.claim.ClaimHeld(context.Background(), &h.resolution, make(chan ports.PortCommand)); err != nil {
		t.Fatalf("ClaimHeld: %v", err)
	}
	if events := h.events(t); len(events) != 0 {
		t.Errorf("events = %v, want none", events)
	}
}
