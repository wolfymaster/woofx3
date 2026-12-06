// Package config reads services.json, the services the orchestrator runs and
// how each is checked, and looks up the engine's runtime settings the way the
// services do.
package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	woofx3config "github.com/wolfymaster/woofx3/common/config"
)

type Config struct {
	Services []Service `json:"services"`
	Build    Build     `json:"build"`
}

type Service struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
	Entry   string `json:"entry,omitempty"`
	Output  string `json:"output"`
	// Args are passed to the binary after its own path.
	Args           []string `json:"args,omitempty"`
	Dependencies   []string `json:"dependencies,omitempty"`
	HealthEndpoint string   `json:"health_endpoint,omitempty"`
	// HealthTimeout is how long the service has, once started, to pass its
	// health check before it is reported unhealthy: a Go duration such as
	// "90s". Empty means defaultHealthTimeout.
	HealthTimeout string `json:"health_timeout,omitempty"`
	// RunOnce marks a step that runs to completion rather than a service that
	// keeps running, such as the database migration. It is started once, the
	// services that depend on it start once it exits with status 0, and any
	// other exit, or a failure to start it, stops the orchestrator. It is
	// never restarted, never asked to stop, and has no health check.
	RunOnce bool `json:"run_once,omitempty"`

	// healthURL and healthTimeout are HealthEndpoint, with its variables
	// expanded, and HealthTimeout, parsed, as set by ResolveService.
	// healthURL is empty when the service has no health endpoint.
	healthURL     string
	healthTimeout time.Duration
}

// ResolvedHealthURL is the service's health endpoint with its variables
// expanded, or empty when it has none. ResolveService sets it.
func (s Service) ResolvedHealthURL() string {
	return s.healthURL
}

// ResolvedHealthTimeout is HealthTimeout parsed, or defaultHealthTimeout
// when it is empty; zero until ResolveService sets it.
func (s Service) ResolvedHealthTimeout() time.Duration {
	return s.healthTimeout
}

type Build struct {
	OutputDir string   `json:"output_dir"`
	Targets   []string `json:"targets"`
}

// ServiceTypeBinary marks a service the build does not produce: a prebuilt
// binary that the packager installs beside the others (the Caddy edge, in the
// container image). A package that did not install it runs without it.
const ServiceTypeBinary = "binary"

// defaultHealthTimeout is how long a starting service with a health endpoint
// has to pass its check, unless its health_timeout says otherwise, before it
// is reported unhealthy and its dependents start anyway.
const defaultHealthTimeout = 30 * time.Second

// FindFile returns the first services.json in startDir or a directory above
// it, or empty when there is none.
func FindFile(startDir string) string {
	dir := startDir
	for {
		configPath := filepath.Join(dir, "services.json")
		if _, err := os.Stat(configPath); err == nil {
			return configPath
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// RuntimeGetenv looks up WOOFX3_* settings the way the services do: the
// overrides the orchestrator sets in their environment, then the process
// environment, then .env, then .woofx3.json, as loaded from the working
// directory the services inherit. Health endpoints expanded with it follow a
// port set in .woofx3.json (apiPort) as well as one set by variable, so they
// check the port the service actually listens on.
func RuntimeGetenv(sources woofx3config.Sources, overrides map[string]string) func(string) string {
	env := woofx3config.MergeByPrecedence(sources.File, sources.Dotenv, sources.Process, overrides)
	return func(key string) string { return env[key] }
}

// Load reads services.json and resolves each enabled service's health
// endpoint with getenv, so a configuration that leaves one unusable stops the
// orchestrator before it starts anything.
func Load(path string, getenv func(string) string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config JSON: %w", err)
	}

	for i, service := range config.Services {
		// A disabled service's endpoint may name variables that only the
		// deployments running it set.
		if !service.Enabled {
			continue
		}
		resolved, err := ResolveService(service, getenv)
		if err != nil {
			return nil, err
		}
		config.Services[i] = resolved
	}

	return &config, nil
}

// ResolveService fills in the fields of service that Load derives from its
// configuration.
func ResolveService(service Service, getenv func(string) string) (Service, error) {
	if service.RunOnce && (service.HealthEndpoint != "" || service.HealthTimeout != "") {
		return Service{}, fmt.Errorf("service %s: a run_once step has no health check; its exit status is its outcome", service.Name)
	}
	service.healthTimeout = defaultHealthTimeout
	if service.HealthTimeout != "" {
		timeout, err := time.ParseDuration(service.HealthTimeout)
		if err != nil {
			return Service{}, fmt.Errorf("service %s: health_timeout: %w", service.Name, err)
		}
		if timeout <= 0 {
			return Service{}, fmt.Errorf("service %s: health_timeout %q is not positive", service.Name, service.HealthTimeout)
		}
		service.healthTimeout = timeout
	}
	if service.HealthEndpoint != "" {
		healthURL, err := resolveEndpoint(service.HealthEndpoint, getenv)
		if err != nil {
			return Service{}, fmt.Errorf("service %s: health_endpoint: %w", service.Name, err)
		}
		service.healthURL = healthURL
	}
	return service, nil
}

// resolveEndpoint fills ${NAME} and ${NAME:-default} in a health endpoint
// from getenv, so services.json can follow a port the deployment configures,
// and checks that the result is an absolute http(s) URL. A variable that is
// unset or empty takes its default; one without a default is an error rather
// than an empty port, which would only show as a check that never passes.
func resolveEndpoint(endpoint string, getenv func(string) string) (string, error) {
	var unset []string
	expanded := os.Expand(endpoint, func(reference string) string {
		name, fallback, hasDefault := strings.Cut(reference, ":-")
		if value := getenv(name); value != "" {
			return value
		}
		if !hasDefault {
			unset = append(unset, name)
		}
		return fallback
	})
	if len(unset) > 0 {
		return "", fmt.Errorf("%q uses %s, which is unset and has no default", endpoint, strings.Join(unset, ", "))
	}

	parsed, err := url.Parse(expanded)
	if err != nil {
		return "", fmt.Errorf("%q expands to %q, which is not a URL: %w", endpoint, expanded, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("%q expands to %q, which is not an http or https URL", endpoint, expanded)
	}
	if parsed.Hostname() == "" || strings.HasSuffix(parsed.Host, ":") {
		return "", fmt.Errorf("%q expands to %q, which has no host or an empty port", endpoint, expanded)
	}
	return expanded, nil
}
