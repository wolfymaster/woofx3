package ports

import (
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	woofx3config "github.com/wolfymaster/woofx3/common/config"

	"orchestrator/internal/config"
)

// shippedConfigDir holds the .woofx3.json and services.json the container
// image and the release archives run.
var shippedConfigDir = filepath.Join("..", "..", "..", "config")

// shippedRuntimeConfig is the shipped .woofx3.json as the orchestrator reads
// it: each key under its variable name.
func shippedRuntimeConfig(t *testing.T) map[string]string {
	t.Helper()
	sources, err := woofx3config.LoadSources(woofx3config.Location{
		RootDir:    t.TempDir(),
		ConfigPath: filepath.Join(shippedConfigDir, ".woofx3.json"),
		Required:   true,
	})
	if err != nil {
		t.Fatalf("load the shipped .woofx3.json: %v", err)
	}
	return sources.File
}

// A port or URL key in the shipped config is a pin: every engine started from
// it would listen on that fixed port instead of a free one.
func TestTheShippedConfigPinsNoServicePortOrURL(t *testing.T) {
	config := shippedRuntimeConfig(t)

	var resolvedKeys []string
	for _, spec := range servicePortSpecs() {
		resolvedKeys = append(resolvedKeys, spec.Key)
		resolvedKeys = append(resolvedKeys, spec.AliasKeys...)
	}
	for _, derived := range derivedURLs() {
		resolvedKeys = append(resolvedKeys, derived.Key)
	}
	for _, key := range resolvedKeys {
		if value, set := config[key]; set {
			t.Errorf("the shipped .woofx3.json sets %s=%q; the orchestrator resolves it", key, value)
		}
	}
}

func TestTheShippedConfigResolvesEveryPortDynamically(t *testing.T) {
	runtimeConfig := shippedRuntimeConfig(t)
	picks := []int{41001, 41002, 41003, 41004, 41005, 41006, 41007}
	store := &memoryPortStore{}

	resolution, err := ResolvePorts(lookupOf(runtimeConfig), &scriptedOpener{ports: picks}, store)
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}

	if len(resolution.Held) != 0 {
		t.Errorf("held ports = %+v, want every port picked for the run", resolution.Held)
	}
	for _, spec := range servicePortSpecs() {
		port := *spec.field(&resolution.Ports)
		if port < picks[0] || port > picks[len(picks)-1] {
			t.Errorf("%s = %d, want one of the picked ports", spec.Name, port)
		}
	}
	if !store.found || store.port != resolution.Ports.SceneManager {
		t.Errorf("saved browser source port = %d (found %v), want %d", store.port, store.found, resolution.Ports.SceneManager)
	}

	services, err := config.Load(filepath.Join(shippedConfigDir, "services.json"), lookupOf(woofx3config.MergeByPrecedence(runtimeConfig, resolution.Env)))
	if err != nil {
		t.Fatalf("load services.json: %v", err)
	}
	want := map[string]string{
		"api":          "http://127.0.0.1:" + strconv.Itoa(resolution.Ports.API) + "/ready",
		"sceneManager": "http://127.0.0.1:" + strconv.Itoa(resolution.Ports.SceneManager) + "/health",
		"connectors":   "http://127.0.0.1:" + strconv.Itoa(resolution.Ports.Connectors) + "/health",
	}
	got := make(map[string]string)
	for _, service := range services.Services {
		if service.Enabled && service.ResolvedHealthURL() != "" {
			got[service.Name] = service.ResolvedHealthURL()
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("health endpoints = %v, want %v", got, want)
	}
}

// The shipped health endpoints have no fallback port: one whose variable is
// missing stops the orchestrator naming it rather than checking a port no
// service listens on.
func TestTheShippedHealthEndpointsRequireTheirPort(t *testing.T) {
	resolution, err := ResolvePorts(lookupOf(nil), &scriptedOpener{ports: []int{41001, 41002, 41003, 41004, 41005, 41006, 41007}}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}

	for _, key := range []string{keyAPIPort, keySceneManagerPort, keyConnectorsPort} {
		t.Run(key, func(t *testing.T) {
			env := maps.Clone(resolution.Env)
			delete(env, key)

			_, err := config.Load(filepath.Join(shippedConfigDir, "services.json"), lookupOf(env))

			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("config.Load = %v, want an error naming %s", err, key)
			}
		})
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
			resolution, err := ResolvePorts(config.RuntimeGetenv(sources, nil), LoopbackOpener{}, &memoryPortStore{})
			if err != nil {
				t.Fatalf("ResolvePorts: %v", err)
			}
			config, err := config.Load(filepath.Join(shippedConfigDir, "services.json"), config.RuntimeGetenv(sources, resolution.Env))
			if err != nil {
				t.Fatalf("load services.json: %v", err)
			}

			for _, service := range config.Services {
				if service.Name == "api" && service.ResolvedHealthURL() != tc.want {
					t.Errorf("api health endpoint = %q, want %q", service.ResolvedHealthURL(), tc.want)
				}
			}
		})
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
	resolution, err := ResolvePorts(config.RuntimeGetenv(sources, nil), LoopbackOpener{}, &memoryPortStore{})
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	config, err := config.Load(filepath.Join(shippedConfigDir, "services.json"), config.RuntimeGetenv(sources, resolution.Env))
	if err != nil {
		t.Fatalf("load services.json: %v", err)
	}

	want := "http://127.0.0.1:" + resolution.Env[keyAPIPort] + "/ready"
	for _, service := range config.Services {
		if service.Name == "api" && service.ResolvedHealthURL() != want {
			t.Errorf("api health endpoint = %q, want %q", service.ResolvedHealthURL(), want)
		}
	}
}
