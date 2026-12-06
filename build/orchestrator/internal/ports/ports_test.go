package ports

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"orchestrator/internal/config"
)

// memoryPortStore is a BrowserSourcePortStore that counts its saves.
type memoryPortStore struct {
	port  int
	found bool
	saves int
}

func (s *memoryPortStore) Load() (int, bool, error) { return s.port, s.found, nil }

func (s *memoryPortStore) Save(port int) error {
	s.port = port
	s.found = true
	s.saves++
	return nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func lookupOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// fakeListener reports a fixed port and holds nothing.
type fakeListener struct{ port int }

func (l fakeListener) Accept() (net.Conn, error) { return nil, errors.New("fake listener") }
func (l fakeListener) Close() error              { return nil }
func (l fakeListener) Addr() net.Addr            { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: l.port} }

// scriptedOpener hands out its ports in order for port 0.
type scriptedOpener struct{ ports []int }

func (o *scriptedOpener) Listen(port int) (net.Listener, error) {
	if port != 0 {
		return fakeListener{port: port}, nil
	}
	if len(o.ports) == 0 {
		return nil, errors.New("no ports left")
	}
	next := o.ports[0]
	o.ports = o.ports[1:]
	return fakeListener{port: next}, nil
}

func allPinned() map[string]string {
	return map[string]string{
		keyAPIPort:                 "5050",
		keyBarkloaderPort:          "9653",
		keyDBProxyPort:             "5555",
		keyMessagebusTCPPort:       "4222",
		keyMessagebusWebSocketPort: "4225",
		keySceneManagerPort:        "9101",
		keyConnectorsPort:          "9102",
	}
}

func TestResolvePortsPinsWin(t *testing.T) {
	cases := []struct {
		name   string
		config map[string]string
		want   ResolvedPorts
	}{
		{
			name:   "every port pinned",
			config: allPinned(),
			want:   ResolvedPorts{API: 5050, Barkloader: 9653, DBProxy: 5555, MessagebusTCP: 4222, MessagebusWebSocket: 4225, SceneManager: 9101, Connectors: 9102},
		},
		{
			name: "the config file spelling of the websocket port",
			config: func() map[string]string {
				config := allPinned()
				delete(config, keyMessagebusWebSocketPort)
				config["WOOFX3_MESSAGEBUS_WEB_SOCKET_PORT"] = "4300"
				return config
			}(),
			want: ResolvedPorts{API: 5050, Barkloader: 9653, DBProxy: 5555, MessagebusTCP: 4222, MessagebusWebSocket: 4300, SceneManager: 9101, Connectors: 9102},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &memoryPortStore{}
			resolution, err := ResolvePorts(lookupOf(tc.config), &scriptedOpener{}, store)
			if err != nil {
				t.Fatalf("ResolvePorts: %v", err)
			}
			if resolution.Ports != tc.want {
				t.Errorf("ports = %+v, want %+v", resolution.Ports, tc.want)
			}
			if store.saves != 0 {
				t.Errorf("saved the browser source port %d times, want never when it is pinned", store.saves)
			}
			if got := len(resolution.HeldFrom(PortPinned)); got != len(servicePortSpecs()) {
				t.Errorf("%d pinned ports held, want %d", got, len(servicePortSpecs()))
			}
		})
	}
}

func TestResolvePortsBlankIsUnset(t *testing.T) {
	config := allPinned()
	config[keyAPIPort] = "  "
	resolution, err := ResolvePorts(lookupOf(config), &scriptedOpener{ports: []int{40001}}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	if resolution.Ports.API != 40001 {
		t.Errorf("api port = %d, want the picked 40001", resolution.Ports.API)
	}
	if resolution.Env[keyAPIPort] != "40001" {
		t.Errorf("%s = %q, want 40001", keyAPIPort, resolution.Env[keyAPIPort])
	}
}

func TestResolvePortsPicksDistinctBindablePorts(t *testing.T) {
	resolution, err := ResolvePorts(lookupOf(nil), LoopbackOpener{}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	seen := make(map[string]bool)
	for _, spec := range servicePortSpecs() {
		port := *spec.field(&resolution.Ports)
		value := strconv.Itoa(port)
		if seen[value] {
			t.Errorf("port %d handed out twice", port)
		}
		seen[value] = true
		listener, err := LoopbackOpener{}.Listen(port)
		if err != nil {
			t.Errorf("%s port %d is not bindable after resolution: %v", spec.Name, port, err)
			continue
		}
		if err := listener.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
	}
}

func TestResolvePortsSkipsAPickThatIsPinned(t *testing.T) {
	config := allPinned()
	delete(config, keyConnectorsPort)
	resolution, err := ResolvePorts(lookupOf(config), &scriptedOpener{ports: []int{5050, 41000}}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	if resolution.Ports.Connectors != 41000 {
		t.Errorf("connectors port = %d, want 41000: 5050 is the api's", resolution.Ports.Connectors)
	}
}

func TestResolvePortsDerivesURLsOnlyWhenUnset(t *testing.T) {
	config := allPinned()
	config["WOOFX3_SCENE_MANAGER_URL"] = "https://scenes.example.test"
	resolution, err := ResolvePorts(lookupOf(config), &scriptedOpener{}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	want := map[string]string{
		"WOOFX3_BARKLOADER_URL":     "http://127.0.0.1:9653",
		"WOOFX3_BARKLOADER_WS_URL":  "ws://127.0.0.1:9653/ws",
		"WOOFX3_DATABASE_PROXY_URL": "http://127.0.0.1:5555",
		"WOOFX3_MESSAGEBUS_URL":     "ws://127.0.0.1:4225",
	}
	for key, value := range want {
		if resolution.Env[key] != value {
			t.Errorf("%s = %q, want %q", key, resolution.Env[key], value)
		}
	}
	if value, set := resolution.Env["WOOFX3_SCENE_MANAGER_URL"]; set {
		t.Errorf("WOOFX3_SCENE_MANAGER_URL = %q, want it left to the configuration", value)
	}
	if value, set := resolution.Env["WOOFX3_API_URL"]; set {
		t.Errorf("WOOFX3_API_URL = %q, want it never set", value)
	}
}

func TestResolvePortsAcceptsAPublicSceneManagerURLOnAnotherPort(t *testing.T) {
	config := allPinned()
	config["WOOFX3_SCENE_MANAGER_URL"] = "http://127.0.0.1:8080"
	resolution, err := ResolvePorts(lookupOf(config), &scriptedOpener{}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v, want the scene manager URL to be free to name the edge's port", err)
	}
	if _, set := resolution.Env["WOOFX3_SCENE_MANAGER_URL"]; set {
		t.Error("WOOFX3_SCENE_MANAGER_URL was overridden, want the configured value left alone")
	}
}

func TestResolvePortsRefusesConflictingConfiguration(t *testing.T) {
	cases := []struct {
		name     string
		change   map[string]string
		wantErr  error
		wantKeys []string
	}{
		{
			name:     "port and URL disagree",
			change:   map[string]string{"WOOFX3_DATABASE_PROXY_URL": "http://127.0.0.1:6000"},
			wantErr:  ErrPortConflict,
			wantKeys: []string{keyDBProxyPort, "WOOFX3_DATABASE_PROXY_URL"},
		},
		{
			name: "websocket alias and URL disagree",
			change: map[string]string{
				keyMessagebusWebSocketPort:          "",
				"WOOFX3_MESSAGEBUS_WEB_SOCKET_PORT": "4300",
				"WOOFX3_MESSAGEBUS_URL":             "ws://127.0.0.1:4225",
			},
			wantErr:  ErrPortConflict,
			wantKeys: []string{"WOOFX3_MESSAGEBUS_WEB_SOCKET_PORT", "WOOFX3_MESSAGEBUS_URL"},
		},
		{
			name:     "two services pinned to one port",
			change:   map[string]string{keyConnectorsPort: "5050"},
			wantErr:  ErrPortConflict,
			wantKeys: []string{keyAPIPort, keyConnectorsPort},
		},
		{
			name:     "not a port",
			change:   map[string]string{keyAPIPort: "70000"},
			wantErr:  ErrInvalidPort,
			wantKeys: []string{keyAPIPort},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := allPinned()
			for key, value := range tc.change {
				config[key] = value
			}
			_, err := ResolvePorts(lookupOf(config), &scriptedOpener{}, &memoryPortStore{})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			for _, key := range tc.wantKeys {
				if !strings.Contains(err.Error(), key) {
					t.Errorf("error %q does not name %s", err, key)
				}
			}
		})
	}
}

func TestResolvePortsAcceptsAgreeingOrPortlessURLs(t *testing.T) {
	config := allPinned()
	config["WOOFX3_DATABASE_PROXY_URL"] = "http://127.0.0.1:5555"
	config["WOOFX3_SCENE_MANAGER_URL"] = "https://scenes.example.test/"
	if _, err := ResolvePorts(lookupOf(config), &scriptedOpener{}, &memoryPortStore{}); err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
}

func TestResolvePortsPersistsTheBrowserSourcePort(t *testing.T) {
	config := allPinned()
	delete(config, keySceneManagerPort)
	store := &memoryPortStore{}

	first, err := ResolvePorts(lookupOf(config), &scriptedOpener{ports: []int{42000}}, store)
	if err != nil {
		t.Fatalf("first ResolvePorts: %v", err)
	}
	second, err := ResolvePorts(lookupOf(config), &scriptedOpener{ports: []int{43000}}, store)
	if err != nil {
		t.Fatalf("second ResolvePorts: %v", err)
	}
	if first.Ports.SceneManager != 42000 || second.Ports.SceneManager != 42000 {
		t.Errorf("browser source ports %d then %d, want 42000 both times", first.Ports.SceneManager, second.Ports.SceneManager)
	}
	if store.saves != 1 {
		t.Errorf("saved %d times, want once", store.saves)
	}
	if len(first.HeldFrom(PortPersisted)) != 0 {
		t.Errorf("first boot holds %v as persisted, want nothing until it is saved", first.HeldFrom(PortPersisted))
	}
	held := second.HeldFrom(PortPersisted)
	if len(held) != 1 || held[0].Port != 42000 || held[0].Key != keySceneManagerPort {
		t.Errorf("second boot persisted held ports = %+v, want sceneManager 42000", held)
	}
}

func TestResolvePortsEnvCoversEveryServiceKey(t *testing.T) {
	resolution, err := ResolvePorts(lookupOf(nil), LoopbackOpener{}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	for _, key := range []string{
		"WOOFX3_API_PORT", "WOOFX3_BARKLOADER_PORT", "WOOFX3_DATABASE_PROXY_PORT",
		"WOOFX3_MESSAGEBUS_SERVER_LISTENING_PORT", "WOOFX3_MESSAGEBUS_WEBSOCKET_PORT",
		"WOOFX3_SCENE_MANAGER_PORT", "WOOFX3_CONNECTORS_PORT",
		"WOOFX3_BARKLOADER_URL", "WOOFX3_BARKLOADER_WS_URL", "WOOFX3_DATABASE_PROXY_URL",
		"WOOFX3_MESSAGEBUS_URL", "WOOFX3_SCENE_MANAGER_URL",
	} {
		if strings.TrimSpace(resolution.Env[key]) == "" {
			t.Errorf("%s is not set for the services", key)
		}
	}
}

func TestCheckHeldPortsNamesAnUnbindableSavedPort(t *testing.T) {
	taken, err := LoopbackOpener{}.Listen(0)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := taken.Addr().(*net.TCPAddr).Port
	held := []HeldPort{{Name: "sceneManager", Key: keySceneManagerPort, Port: port, Origin: PortPersisted}}

	err = CheckHeldPorts(LoopbackOpener{}, held)
	var unavailable *PortUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("err = %v, want a PortUnavailableError", err)
	}
	for _, want := range []string{"sceneManager", strconv.Itoa(port), "saved browser source port"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}

	if err := taken.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := CheckHeldPorts(LoopbackOpener{}, held); err != nil {
		t.Errorf("CheckHeldPorts on a free port: %v", err)
	}
}

func TestEveryServicePortNamesAShippedService(t *testing.T) {
	config, err := config.Load(filepath.Join(shippedConfigDir, "services.json"), lookupOf(allPinned()))
	if err != nil {
		t.Fatalf("load services.json: %v", err)
	}
	shipped := make(map[string]bool)
	for _, service := range config.Services {
		shipped[service.Name] = true
	}
	for _, spec := range servicePortSpecs() {
		if !shipped[spec.Service] {
			t.Errorf("port %s names service %q, which services.json does not have", spec.Name, spec.Service)
		}
	}
}
