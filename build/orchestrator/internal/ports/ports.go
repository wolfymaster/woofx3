// Package ports decides the port every service listens on, keeps the browser
// source port across runs, and claims the ports before any service starts:
// a pinned or saved port that cannot be bound holds the boot for a
// supervisor's decision, and the diagnosis names what holds it.
package ports

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// ResolvedPorts is the port every service listens on for one run of the
// engine. The JSON names are the "ports" of the ready status event, which a
// desktop supervisor reads to reach the engine.
type ResolvedPorts struct {
	API                 int `json:"api"`
	Barkloader          int `json:"barkloader"`
	DBProxy             int `json:"dbProxy"`
	MessagebusTCP       int `json:"messagebusTcp"`
	MessagebusWebSocket int `json:"messagebusWebSocket"`
	SceneManager        int `json:"sceneManager"`
	Connectors          int `json:"connectors"`
}

// portSpec is one service port the orchestrator resolves and hands every
// service in Key.
type portSpec struct {
	// Name is the port's name in ResolvedPorts' JSON and in errors.
	Name string
	// Service is the services.json name of the service listening on it.
	Service string
	Key     string
	// AliasKeys are other spellings a pin may arrive under: a config file
	// key's camelCase decides its variable name, so messagebusWebSocketPort
	// arrives as WOOFX3_MESSAGEBUS_WEB_SOCKET_PORT.
	AliasKeys []string
	// Persisted marks the port a user copies into other programs (the
	// browser source URL in OBS): when not pinned it is picked once, saved,
	// and reused on every later boot.
	Persisted bool
	field     func(*ResolvedPorts) *int
}

// derivedURL is a URL the services read to reach one of the ports, set from
// the resolved port unless it is configured itself.
type derivedURL struct {
	Key     string
	PortKey string
	// Format takes the port.
	Format string
	// Public marks a URL that is allowed to name the engine's public address,
	// such as the edge in front of it, so its port need not be the service's
	// own listening port.
	Public bool
}

const loopbackHost = "127.0.0.1"

// maxPortPicks bounds the free ports requested for one dynamic port. The OS
// hands out a port another key pinned only by coincidence, so a few tries
// are plenty; running out means something is badly wrong with the host.
const maxPortPicks = 16

const (
	keyAPIPort                 = "WOOFX3_API_PORT"
	keyBarkloaderPort          = "WOOFX3_BARKLOADER_PORT"
	keyDBProxyPort             = "WOOFX3_DATABASE_PROXY_PORT"
	keyMessagebusTCPPort       = "WOOFX3_MESSAGEBUS_SERVER_LISTENING_PORT"
	keyMessagebusWebSocketPort = "WOOFX3_MESSAGEBUS_WEBSOCKET_PORT"
	keySceneManagerPort        = "WOOFX3_SCENE_MANAGER_PORT"
	keyConnectorsPort          = "WOOFX3_CONNECTORS_PORT"
)

// servicePortSpecs are the ports the services need. Each service fails at
// startup naming a missing one, so every key here reaches every service.
func servicePortSpecs() []portSpec {
	return []portSpec{
		{Name: "api", Service: "api", Key: keyAPIPort, field: func(p *ResolvedPorts) *int { return &p.API }},
		{Name: "barkloader", Service: "barkloader", Key: keyBarkloaderPort, field: func(p *ResolvedPorts) *int { return &p.Barkloader }},
		{Name: "dbProxy", Service: "db-proxy", Key: keyDBProxyPort, field: func(p *ResolvedPorts) *int { return &p.DBProxy }},
		{Name: "messagebusTcp", Service: "message-bus", Key: keyMessagebusTCPPort, field: func(p *ResolvedPorts) *int { return &p.MessagebusTCP }},
		{
			Name:      "messagebusWebSocket",
			Service:   "message-bus",
			Key:       keyMessagebusWebSocketPort,
			AliasKeys: []string{"WOOFX3_MESSAGEBUS_WEB_SOCKET_PORT"},
			field:     func(p *ResolvedPorts) *int { return &p.MessagebusWebSocket },
		},
		{Name: "sceneManager", Service: "sceneManager", Key: keySceneManagerPort, Persisted: true, field: func(p *ResolvedPorts) *int { return &p.SceneManager }},
		{Name: "connectors", Service: "connectors", Key: keyConnectorsPort, field: func(p *ResolvedPorts) *int { return &p.Connectors }},
	}
}

// derivedURLs are the service URLs that follow the resolved ports.
// WOOFX3_API_URL is not among them: it may be the engine's public URL.
func derivedURLs() []derivedURL {
	return []derivedURL{
		{Key: "WOOFX3_BARKLOADER_URL", PortKey: keyBarkloaderPort, Format: "http://" + loopbackHost + ":%d"},
		{Key: "WOOFX3_BARKLOADER_WS_URL", PortKey: keyBarkloaderPort, Format: "ws://" + loopbackHost + ":%d/ws"},
		{Key: "WOOFX3_DATABASE_PROXY_URL", PortKey: keyDBProxyPort, Format: "http://" + loopbackHost + ":%d"},
		{Key: "WOOFX3_MESSAGEBUS_URL", PortKey: keyMessagebusWebSocketPort, Format: "ws://" + loopbackHost + ":%d"},
		{Key: "WOOFX3_SCENE_MANAGER_URL", PortKey: keySceneManagerPort, Format: "http://" + loopbackHost + ":%d", Public: true},
	}
}

// PortOrigin is where a resolved port came from.
type PortOrigin int

const (
	// PortDynamic is a free port picked for this run.
	PortDynamic PortOrigin = iota + 1
	// PortPinned is a port set in the configuration.
	PortPinned
	// PortPersisted is the browser source port an earlier run picked and
	// saved.
	PortPersisted
)

// HeldPort is a port that must be used as is: a pin or the saved browser
// source port. It is never replaced silently when it cannot be bound.
type HeldPort struct {
	Name string
	// Service is the services.json name of the service listening on it.
	Service string
	// Key is the configuration key the port was pinned under, which may be
	// an alias; for the saved browser source port, the port's own key.
	Key    string
	Port   int
	Origin PortOrigin
}

// PortResolution is the outcome of ResolvePorts.
type PortResolution struct {
	Ports ResolvedPorts
	// Env is every port key and each derived URL that is not configured,
	// set in every service's environment.
	Env  map[string]string
	Held []HeldPort
}

// HeldFrom returns the held ports of origin.
func (r PortResolution) HeldFrom(origin PortOrigin) []HeldPort {
	var out []HeldPort
	for _, held := range r.Held {
		if held.Origin == origin {
			out = append(out, held)
		}
	}
	return out
}

var errUnknownPortName = errors.New("no service port has this name")

// movePort moves the port called name to port, with its variable, the
// derived URLs the orchestrator sets from it, and its held entry. Only a
// port the orchestrator chose moves: a pin is never replaced.
func (r *PortResolution) movePort(name string, port int) error {
	for _, spec := range servicePortSpecs() {
		if spec.Name != name {
			continue
		}
		*spec.field(&r.Ports) = port
		r.Env[spec.Key] = strconv.Itoa(port)
		for _, derived := range derivedURLs() {
			if _, set := r.Env[derived.Key]; set && derived.PortKey == spec.Key {
				r.Env[derived.Key] = fmt.Sprintf(derived.Format, port)
			}
		}
		for i := range r.Held {
			if r.Held[i].Name == name {
				r.Held[i].Port = port
			}
		}
		return nil
	}
	return fmt.Errorf("%w: %q", errUnknownPortName, name)
}

// inUse maps every resolved port to its name.
func (r PortResolution) inUse() map[int]string {
	ports := make(map[int]string)
	for _, spec := range servicePortSpecs() {
		ports[*spec.field(&r.Ports)] = spec.Name
	}
	return ports
}

// isHeld reports whether the port called name is a pin or the saved one.
func (r PortResolution) isHeld(name string) bool {
	for _, held := range r.Held {
		if held.Name == name {
			return true
		}
	}
	return false
}

// PortOpener binds a TCP port on the loopback interface; port 0 asks the OS
// for a free one.
type PortOpener interface {
	Listen(port int) (net.Listener, error)
}

// LoopbackOpener is the PortOpener of a real run.
type LoopbackOpener struct{}

func (LoopbackOpener) Listen(port int) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort(loopbackHost, strconv.Itoa(port)))
}

// BrowserSourcePortStore keeps the browser source port across runs. Load
// reports found false when no port was saved.
type BrowserSourcePortStore interface {
	Load() (port int, found bool, err error)
	Save(port int) error
}

var (
	// ErrInvalidPort is a configured port that is not a TCP port number.
	ErrInvalidPort = errors.New("not a TCP port")
	// ErrPortConflict is configuration that sets two keys against each
	// other: one port for two services, or a port and a URL that disagree.
	ErrPortConflict = errors.New("port configuration conflict")
)

// ResolvePorts decides every service port. A port set in lookup (the merged
// configuration; blank is unset) is a pin and is used as is. An unpinned
// browser source port is read from store, or picked and saved there the
// first time. Every other port is picked free from opener for this run, and
// no port is handed out twice.
func ResolvePorts(lookup func(string) string, opener PortOpener, store BrowserSourcePortStore) (PortResolution, error) {
	specs := servicePortSpecs()
	resolution := PortResolution{Env: make(map[string]string)}
	byPort := make(map[int]string)
	byKey := make(map[string]int)
	// pinnedBy maps a pinned port's Key to the key it was pinned under.
	pinnedBy := make(map[string]string)
	assign := func(spec portSpec, port int, origin PortOrigin, heldKey string, source string) error {
		if other, taken := byPort[port]; taken {
			return fmt.Errorf("%w: %s and %s are both port %d", ErrPortConflict, other, source, port)
		}
		byPort[port] = source
		byKey[spec.Key] = port
		*spec.field(&resolution.Ports) = port
		resolution.Env[spec.Key] = strconv.Itoa(port)
		if origin != PortDynamic {
			resolution.Held = append(resolution.Held, HeldPort{Name: spec.Name, Service: spec.Service, Key: heldKey, Port: port, Origin: origin})
		}
		return nil
	}

	var unpinned []portSpec
	for _, spec := range specs {
		key, value := pinnedValue(lookup, spec)
		if value == "" {
			unpinned = append(unpinned, spec)
			continue
		}
		port, err := parsePort(value)
		if err != nil {
			return PortResolution{}, fmt.Errorf("%s=%q: %w", key, value, err)
		}
		if err := assign(spec, port, PortPinned, key, key); err != nil {
			return PortResolution{}, err
		}
		pinnedBy[spec.Key] = key
	}

	var dynamic []portSpec
	for _, spec := range unpinned {
		if !spec.Persisted {
			dynamic = append(dynamic, spec)
			continue
		}
		port, found, err := store.Load()
		if err != nil {
			return PortResolution{}, fmt.Errorf("reading the saved browser source port: %w", err)
		}
		if !found {
			dynamic = append(dynamic, spec)
			continue
		}
		if err := assign(spec, port, PortPersisted, spec.Key, "the saved browser source port"); err != nil {
			return PortResolution{}, err
		}
	}

	picked, err := pickFreePorts(opener, len(dynamic), byPort)
	if err != nil {
		return PortResolution{}, err
	}
	for i, spec := range dynamic {
		if spec.Persisted {
			if err := store.Save(picked[i]); err != nil {
				return PortResolution{}, fmt.Errorf("saving the browser source port: %w", err)
			}
		}
		if err := assign(spec, picked[i], PortDynamic, spec.Key, spec.Key); err != nil {
			return PortResolution{}, err
		}
	}

	for _, derived := range derivedURLs() {
		configured := strings.TrimSpace(lookup(derived.Key))
		if configured == "" {
			resolution.Env[derived.Key] = fmt.Sprintf(derived.Format, byKey[derived.PortKey])
			continue
		}
		pinKey, pinned := pinnedBy[derived.PortKey]
		if !pinned || derived.Public {
			continue
		}
		if err := checkURLAgreesWithPin(derived.Key, configured, pinKey, byKey[derived.PortKey]); err != nil {
			return PortResolution{}, err
		}
	}

	return resolution, nil
}

// pinnedValue returns the key a port is pinned under and its value, or an
// empty value when it is not pinned.
func pinnedValue(lookup func(string) string, spec portSpec) (string, string) {
	for _, key := range append([]string{spec.Key}, spec.AliasKeys...) {
		if value := strings.TrimSpace(lookup(key)); value != "" {
			return key, value
		}
	}
	return spec.Key, ""
}

func parsePort(value string) (int, error) {
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, ErrInvalidPort
	}
	return port, nil
}

// checkURLAgreesWithPin refuses a configured URL whose explicit port is not
// the port pinned for the same service: one of the two would point the
// services at a port nothing listens on. A URL without a port has nothing to
// disagree with.
func checkURLAgreesWithPin(urlKey, configured, pinKey string, pinned int) error {
	parsed, err := url.Parse(configured)
	if err != nil {
		return fmt.Errorf("%s=%q: %w", urlKey, configured, err)
	}
	if parsed.Port() == "" {
		return nil
	}
	port, err := parsePort(parsed.Port())
	if err != nil {
		return fmt.Errorf("%s=%q: %w", urlKey, configured, err)
	}
	if port == pinned {
		return nil
	}
	return fmt.Errorf("%w: %s=%d and %s=%q disagree on the port", ErrPortConflict, pinKey, pinned, urlKey, configured)
}

// pickFreePorts asks opener for count free ports, none of them in taken.
// Every listener stays open until all are picked, so the OS cannot hand the
// same port out twice.
func pickFreePorts(opener PortOpener, count int, taken map[int]string) (picked []int, err error) {
	var listeners []net.Listener
	defer func() {
		for _, listener := range listeners {
			if closeErr := listener.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("releasing a picked port: %w", closeErr))
			}
		}
	}()
	for range count {
		port, err := pickFreePort(opener, taken, &listeners)
		if err != nil {
			return nil, err
		}
		picked = append(picked, port)
	}
	return picked, nil
}

func pickFreePort(opener PortOpener, taken map[int]string, listeners *[]net.Listener) (int, error) {
	for range maxPortPicks {
		listener, err := opener.Listen(0)
		if err != nil {
			return 0, fmt.Errorf("picking a free port: %w", err)
		}
		*listeners = append(*listeners, listener)
		address, ok := listener.Addr().(*net.TCPAddr)
		if !ok {
			return 0, fmt.Errorf("picking a free port: listener address %v is not TCP", listener.Addr())
		}
		if _, conflict := taken[address.Port]; !conflict {
			return address.Port, nil
		}
	}
	return 0, fmt.Errorf("picking a free port: every one of %d tries was a port already configured", maxPortPicks)
}

// PortUnavailableError is a held port that cannot be bound.
type PortUnavailableError struct {
	Port HeldPort
	Err  error
}

func (e *PortUnavailableError) Error() string {
	if e.Port.Origin == PortPersisted {
		return fmt.Sprintf("%s cannot listen on %s:%d, the saved browser source port (set %s to choose another): %v",
			e.Port.Name, loopbackHost, e.Port.Port, e.Port.Key, e.Err)
	}
	return fmt.Sprintf("%s cannot listen on %s:%d, set by %s: %v", e.Port.Name, loopbackHost, e.Port.Port, e.Port.Key, e.Err)
}

func (e *PortUnavailableError) Unwrap() error { return e.Err }

// CheckHeldPorts binds and releases each held port, and returns a
// *PortUnavailableError for the first that cannot be bound. A held port is
// never swapped for another, so the services would only crash-loop on it.
func CheckHeldPorts(opener PortOpener, held []HeldPort) error {
	for _, port := range held {
		listener, err := opener.Listen(port.Port)
		if err != nil {
			return &PortUnavailableError{Port: port, Err: err}
		}
		if err := listener.Close(); err != nil {
			return fmt.Errorf("releasing %s port %d after checking it: %w", port.Name, port.Port, err)
		}
	}
	return nil
}
