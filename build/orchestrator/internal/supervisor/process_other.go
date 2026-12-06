//go:build !windows

package supervisor

import (
	"os"
	"syscall"
)

// startOSProcess starts a service in the orchestrator's process group.
func startOSProcess(path string, argv []string, attr *os.ProcAttr) (serviceHandle, error) {
	process, err := os.StartProcess(path, argv, attr)
	if err != nil {
		return nil, err
	}
	return osProcess{process: process}, nil
}

// RequestStop sends SIGTERM, which every service handles as a graceful
// shutdown. Run-once steps are never sent it (see StopAll).
func (p osProcess) RequestStop() error {
	return p.process.Signal(syscall.SIGTERM)
}

// BindServicesToOrchestratorLifetime does nothing here, so services outlive an
// orchestrator killed with SIGKILL.
func BindServicesToOrchestratorLifetime() error {
	return nil
}
