package main

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"syscall"
	"testing"
)

// refusingOpener refuses every specific port in refused, as if something
// else held it, and binds everything else on the loopback interface.
type refusingOpener struct {
	refused func(port int) bool
}

func (o refusingOpener) Listen(port int) (net.Listener, error) {
	if port != 0 && o.refused(port) {
		return nil, &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	}
	return loopbackOpener{}.Listen(port)
}

func TestReclaimDynamic(t *testing.T) {
	tests := []struct {
		name string
		// refuse decides, given the resolution, which ports are taken.
		refuse      func(resolution PortResolution) func(port int) bool
		wantMoved   []string
		wantErr     bool
		wantService string
	}{
		{
			name:   "free ports stay",
			refuse: func(PortResolution) func(int) bool { return func(int) bool { return false } },
		},
		{
			name: "a taken port and the saved browser source port picked this boot move",
			refuse: func(r PortResolution) func(int) bool {
				taken := map[int]bool{r.Ports.Barkloader: true, r.Ports.SceneManager: true}
				return func(port int) bool { return taken[port] }
			},
			wantMoved: []string{"barkloader", "sceneManager"},
		},
		{
			name: "a port that is taken every time fails with a diagnosis",
			refuse: func(r PortResolution) func(int) bool {
				return func(port int) bool { return port != r.Ports.API }
			},
			wantErr:     true,
			wantService: "barkloader",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &memoryPortStore{}
			resolution, err := ResolvePorts(lookupOf(map[string]string{keyAPIPort: "5050"}), loopbackOpener{}, store)
			if err != nil {
				t.Fatalf("ResolvePorts: %v", err)
			}
			before := resolution.Ports
			opener := refusingOpener{refused: test.refuse(resolution)}
			reporter, err := newStatusReporter(supervisionOptions{}, nil, newFakeClock(), discardLogger())
			if err != nil {
				t.Fatalf("reporter: %v", err)
			}
			claim := NewPortClaim(opener, fakeOwnerFinder{}, store, reporter, discardLogger(), func(string) PortSource { return SourceEnv })

			err = claim.ReclaimDynamic(context.Background(), &resolution)
			if test.wantErr {
				var conflict *PortConflictError
				if !errors.As(err, &conflict) {
					t.Fatalf("ReclaimDynamic = %v, want a PortConflictError", err)
				}
				if conflict.Diagnosis.Service != test.wantService || conflict.Diagnosis.Source != SourceDynamic || conflict.Diagnosis.ErrorCode == 0 {
					t.Errorf("diagnosis = %+v", conflict.Diagnosis)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReclaimDynamic: %v", err)
			}

			moved := map[string]bool{}
			for _, name := range test.wantMoved {
				moved[name] = true
			}
			for _, spec := range servicePortSpecs() {
				was, now := *spec.field(&before), *spec.field(&resolution.Ports)
				if moved[spec.Name] == (was == now) {
					t.Errorf("%s: %d -> %d, want moved %v", spec.Name, was, now, moved[spec.Name])
				}
				if resolution.Env[spec.Key] != strconv.Itoa(now) {
					t.Errorf("%s = %q, want %d", spec.Key, resolution.Env[spec.Key], now)
				}
			}
			if want := "ws://127.0.0.1:" + strconv.Itoa(resolution.Ports.Barkloader) + "/ws"; resolution.Env["WOOFX3_BARKLOADER_WS_URL"] != want {
				t.Errorf("WOOFX3_BARKLOADER_WS_URL = %q, want %q", resolution.Env["WOOFX3_BARKLOADER_WS_URL"], want)
			}
			if store.port != resolution.Ports.SceneManager {
				t.Errorf("saved browser source port %d, resolved %d", store.port, resolution.Ports.SceneManager)
			}
			if resolution.Ports.API != 5050 {
				t.Errorf("the pinned api port moved to %d", resolution.Ports.API)
			}
		})
	}
}
