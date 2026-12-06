package ports

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBrowserSourcePortFileRoundTrips(t *testing.T) {
	stateDir := t.TempDir()
	store := NewBrowserSourcePortFile(stateDir)

	if _, found, err := store.Load(); err != nil || found {
		t.Fatalf("Load before any save = found %v, %v; want nothing", found, err)
	}
	if err := store.Save(45123); err != nil {
		t.Fatalf("Save: %v", err)
	}
	port, found, err := NewBrowserSourcePortFile(stateDir).Load()
	if err != nil || !found || port != 45123 {
		t.Fatalf("Load = %d, %v, %v; want 45123", port, found, err)
	}

	dataDir := filepath.Join(stateDir, "data")
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatalf("read data dir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("data dir holds %d entries, want ports.json alone: no temporary files left", len(entries))
	}
	if runtime.GOOS != "windows" {
		assertMode(t, filepath.Join(dataDir, "ports.json"), 0o600)
	}
}

func TestBrowserSourcePortFileRefusesABadFile(t *testing.T) {
	cases := []struct {
		name     string
		contents string
		wantErr  error
	}{
		{name: "not JSON", contents: "9101"},
		{name: "no port", contents: `{}`, wantErr: ErrInvalidPort},
		{name: "out of range", contents: `{"sceneManager": 70000}`, wantErr: ErrInvalidPort},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(stateDir, "data"), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(filepath.Join(stateDir, "data", "ports.json"), []byte(tc.contents), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			_, _, err := NewBrowserSourcePortFile(stateDir).Load()
			if err == nil {
				t.Fatal("Load accepted a bad file")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

// The saved port is reused on the next boot, so the browser source URL a
// user pasted into OBS keeps working.
func TestResolvePortsReusesThePortSavedOnDisk(t *testing.T) {
	stateDir := t.TempDir()
	config := allPinned()
	delete(config, keySceneManagerPort)

	first, err := ResolvePorts(lookupOf(config), &scriptedOpener{ports: []int{42001}}, NewBrowserSourcePortFile(stateDir))
	if err != nil {
		t.Fatalf("first ResolvePorts: %v", err)
	}
	second, err := ResolvePorts(lookupOf(config), &scriptedOpener{ports: []int{43001}}, NewBrowserSourcePortFile(stateDir))
	if err != nil {
		t.Fatalf("second ResolvePorts: %v", err)
	}
	if first.Ports.SceneManager != 42001 || second.Ports.SceneManager != 42001 {
		t.Errorf("browser source ports %d then %d, want 42001 both times", first.Ports.SceneManager, second.Ports.SceneManager)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}
