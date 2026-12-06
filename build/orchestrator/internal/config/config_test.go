package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"orchestrator/internal/ports"
)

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

	_, err := Load(path, func(string) string { return "" })

	if err == nil || !strings.Contains(err.Error(), "WOOFX3_API_PORT") {
		t.Fatalf("Load = %v, want an error naming the unset variable", err)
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

	if _, err := Load(path, func(string) string { return "" }); err != nil {
		t.Fatalf("Load: %v", err)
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
			resolved, err := ResolveService(Service{Name: "api", HealthTimeout: tc.timeout}, func(string) string { return "" })
			if err != nil {
				t.Fatalf("ResolveService: %v", err)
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
			if _, err := ResolveService(Service{Name: "api", HealthTimeout: timeout}, func(string) string { return "" }); err == nil {
				t.Errorf("health_timeout %q was accepted", timeout)
			}
		})
	}
}

func TestResolveServiceRefusesAHealthCheckOnARunOnceStep(t *testing.T) {
	cases := []Service{
		{Name: "migrate", RunOnce: true, HealthEndpoint: "http://127.0.0.1:1/health"},
		{Name: "migrate", RunOnce: true, HealthTimeout: "90s"},
	}
	for _, service := range cases {
		if _, err := ResolveService(service, func(string) string { return "" }); err == nil {
			t.Errorf("ResolveService(%+v) = nil error, want a refusal", service)
		}
	}
}

// shippedPortsEnv looks up every port variable as the orchestrator sets them,
// which the shipped services.json's health endpoints require.
func shippedPortsEnv(t *testing.T) func(string) string {
	t.Helper()
	resolution, err := ports.ResolvePorts(func(string) string { return "" }, ports.LoopbackOpener{}, ports.NewBrowserSourcePortFile(t.TempDir()))
	if err != nil {
		t.Fatalf("ResolvePorts: %v", err)
	}
	return func(key string) string { return resolution.Env[key] }
}

// Service executables sort together in a listing, so each one carries the
// woofx3. prefix; caddy is third-party and keeps its own name.
func TestShippedServiceOutputsArePrefixedAndUnique(t *testing.T) {
	config, err := Load(filepath.Join("..", "..", "..", "config", "services.json"), shippedPortsEnv(t))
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
