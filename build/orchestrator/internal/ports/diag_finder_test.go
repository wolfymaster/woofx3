package ports

import (
	"context"
	"os"
	"runtime"
	"testing"
)

func TestThePlatformFinderNamesThisProcessAsTheOwnerOfItsListener(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("the lsof finder depends on lsof being installed")
	}
	taken := listenLoopback(t)

	owner, err := NewPortOwnerFinder().FindOwner(context.Background(), listenerPort(taken))
	if err != nil {
		t.Fatalf("FindOwner: %v", err)
	}
	if owner.Process == nil || owner.Process.PID != os.Getpid() {
		t.Fatalf("owner = %+v, want this process (pid %d)", owner.Process, os.Getpid())
	}
	if owner.Process.Name == "" {
		t.Error("the owner has no name")
	}
}

func TestThePlatformFinderReportsNoOwnerForAFreePort(t *testing.T) {
	taken := listenLoopback(t)
	port := listenerPort(taken)
	if err := taken.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	owner, err := NewPortOwnerFinder().FindOwner(context.Background(), port)
	if err != nil {
		t.Fatalf("FindOwner: %v", err)
	}
	if owner.Process != nil {
		t.Errorf("owner of a free port = %+v", owner.Process)
	}
}
