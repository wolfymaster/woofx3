package ports

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"orchestrator/internal/fsutil"
)

// portsFile holds the ports an engine keeps across runs, under
// <state dir>/data for the reason the engine secrets sit there (see
// internal/secrets): that tree is what an engine persists.
var portsFile = filepath.Join("data", "ports.json")

const (
	portsDirMode  fs.FileMode = 0o755
	portsFileMode fs.FileMode = 0o600
)

// savedPorts is the JSON shape of portsFile.
type savedPorts struct {
	SceneManager int `json:"sceneManager"`
}

// BrowserSourcePortFile is the BrowserSourcePortStore of a real run: a JSON
// file in the engine's state directory.
type BrowserSourcePortFile struct {
	path string
}

// NewBrowserSourcePortFile keeps the browser source port under stateDir (see
// datadir.StateDir).
func NewBrowserSourcePortFile(stateDir string) *BrowserSourcePortFile {
	return &BrowserSourcePortFile{path: filepath.Join(stateDir, portsFile)}
}

// Load returns the saved port. A file that exists but does not hold a port
// is an error rather than a reason to pick a new one: the user may have
// copied the old port into OBS.
func (f *BrowserSourcePortFile) Load() (int, bool, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reading %s: %w", f.path, err)
	}
	var saved savedPorts
	if err := json.Unmarshal(data, &saved); err != nil {
		return 0, false, fmt.Errorf("parsing %s: %w", f.path, err)
	}
	if saved.SceneManager < 1 || saved.SceneManager > 65535 {
		return 0, false, fmt.Errorf("%s: sceneManager %d: %w", f.path, saved.SceneManager, ErrInvalidPort)
	}
	return saved.SceneManager, true, nil
}

func (f *BrowserSourcePortFile) Save(port int) error {
	data, err := json.Marshal(savedPorts{SceneManager: port})
	if err != nil {
		return fmt.Errorf("encoding the saved ports: %w", err)
	}
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, portsDirMode); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	return fsutil.WriteFileAtomic(dir, filepath.Base(f.path), data, portsFileMode)
}
