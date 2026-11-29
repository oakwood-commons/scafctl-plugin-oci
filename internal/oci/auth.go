package oci

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	sdkplugin "github.com/oakwood-commons/scafctl-plugin-sdk/plugin"
	"gopkg.in/yaml.v3"
)

// defaultBinaryName is the fallback config directory name used when the host
// does not supply a valid BinaryName in ProviderConfig.
const defaultBinaryName = "scafctl"

// registryAuthHandlers maps well-known registries to the scafctl auth handler
// that can produce tokens for them.
var registryAuthHandlers = map[string]string{
	"ghcr.io":              "github",
	"gcr.io":               "gcp",
	"pkg.dev":              "gcp",
	"azurecr.io":           "entra",
	"docker.io":            "",
	"registry-1.docker.io": "",
	"index.docker.io":      "",
}

// --- staticKeychain: explicit credentials from settings ---

type staticKeychain struct {
	registry string
	auth     authn.Authenticator
}

func (k *staticKeychain) Resolve(resource authn.Resource) (authn.Authenticator, error) {
	if k.registry == "" {
		return authn.Anonymous, nil
	}
	target := resource.RegistryStr()
	if target == k.registry || (target == name.DefaultRegistry && k.registry == "docker.io") {
		return k.auth, nil
	}
	return authn.Anonymous, nil
}

func newStaticKeychain(registry, username, password string) authn.Keychain {
	return &staticKeychain{
		registry: registry,
		auth:     &authn.Basic{Username: username, Password: password},
	}
}

// --- hostKeychain: calls back to host broker for tokens ---

type hostKeychain struct {
	ctx        context.Context
	binaryName string
	handler    string
	scope      string
	username   string
}

func (k *hostKeychain) Resolve(resource authn.Resource) (authn.Authenticator, error) {
	hc := sdkplugin.HostClientFromContext(k.ctx)
	if hc == nil {
		return authn.Anonymous, nil
	}

	handler := k.handler
	if handler == "" {
		detected, known := detectAuthHandler(resource.RegistryStr())
		if known {
			if detected == "" {
				// Registry is explicitly mapped as "no handler needed" (e.g., docker.io).
				return authn.Anonymous, nil
			}
			handler = detected
		}
	}

	// For unknown registries, look up the handler from the host's config.
	// customOAuth2 entries in config.yaml map registries to auth handlers
	// (e.g., registry.example.com -> custom-registry).
	registryHost := resource.RegistryStr()
	var mappedUsername string
	if handler == "" {
		if mapping := lookupRegistryHandler(k.binaryName, registryHost); mapping != nil {
			handler = mapping.Handler
			mappedUsername = mapping.Username
		}
	}

	// Last resort: try registry hostname itself as the handler.
	if handler == "" {
		handler = registryHost
	}

	return k.tryHandler(hc, handler, registryHost, mappedUsername)
}

// tryHandler attempts to get a token from a specific auth handler.
func (k *hostKeychain) tryHandler(hc *sdkplugin.HostServiceClient, handler, registryHost, mappedUsername string) (authn.Authenticator, error) {
	scope := k.scope
	if scope == "" {
		scope = defaultScopeForHandler(handler)
	}

	resp, err := hc.GetAuthToken(k.ctx, handler, scope, 60, false)
	if err != nil {
		// If the handler or scope were explicitly configured, surface the error
		// so callers can distinguish broker failures from anonymous fallback.
		if k.handler != "" || k.scope != "" {
			return nil, fmt.Errorf("host auth broker (%s): %w", handler, err)
		}
		return authn.Anonymous, nil
	}

	username := k.username
	if username == "" {
		// Prefer username from customOAuth2 config.yaml mapping (e.g., $oauthtoken).
		if mappedUsername != "" {
			username = mappedUsername
		}
	}
	if username == "" {
		// Fall back to registries.json for a username hint.
		// Look up by registry hostname first (keys in registries.json are
		// registry hostnames), then fall back to handler name.
		if cfg, err := loadRegistriesConfig(k.binaryName); err == nil {
			if entry, ok := cfg.Registries[registryHost]; ok && entry.Username != "" {
				username = entry.Username
			} else if entry, ok := cfg.Registries[handler]; ok && entry.Username != "" {
				username = entry.Username
			}
		}
	}
	if username == "" {
		username = "x-access-token"
	}

	return &authn.Basic{Username: username, Password: resp.AccessToken}, nil
}

// --- scafctlKeychain: reads from host CLI or scafctl credential store ---

// scafctlKeychain reads credentials from the host CLI's registries.json (falling
// back to scafctl's registries.json) and the associated container auth files.
// This allows the plugin to use credentials stored by `<cli> catalog login`
// without requiring Docker or `--write-registry-auth`.
type scafctlKeychain struct {
	binaryName string
}

// registriesConfig represents the structure of ~/.config/<cli>/registries.json.
type registriesConfig struct {
	Registries map[string]registryEntry `json:"registries"`
}

type registryEntry struct {
	Username          string `json:"username"`
	ContainerAuthFile string `json:"containerAuthFile"`
}

// dockerConfig represents a container auth file (Docker/Podman format).
type dockerConfig struct {
	Auths map[string]dockerAuth `json:"auths"`
}

type dockerAuth struct {
	Auth string `json:"auth"` // base64(username:password)
}

func (k *scafctlKeychain) Resolve(resource authn.Resource) (authn.Authenticator, error) {
	registry := resource.RegistryStr()

	for _, app := range candidateConfigApps(k.binaryName) {
		cfg, err := loadAppRegistriesConfig(app)
		if err != nil {
			continue
		}

		// Look up registry in this candidate config.
		entry, ok := cfg.Registries[registry]
		if !ok {
			// Try canonical name mapping (index.docker.io <-> docker.io).
			if registry == name.DefaultRegistry {
				entry, ok = cfg.Registries["docker.io"]
			}
		}

		if ok && entry.ContainerAuthFile != "" {
			auth, err := readContainerAuth(entry.ContainerAuthFile, registry)
			if err == nil && auth != nil {
				return auth, nil
			}
		}
	}

	// Always try the default container auth locations, even if the registry
	// wasn't in registries.json. Credentials stored by `scafctl catalog login`
	// or similar container tools may be in these files.
	for _, path := range scafctlAuthFilePaths() {
		auth, err := readContainerAuth(path, registry)
		if err == nil && auth != nil {
			return auth, nil
		}
	}

	return authn.Anonymous, nil
}

// loadAppRegistriesConfig reads registries.json for a single sanitized CLI app name.
func loadAppRegistriesConfig(appName string) (*registriesConfig, error) {
	path := configPath(appName, "registries.json")
	if path == "" {
		return nil, fmt.Errorf("no registries config found")
	}
	//#nosec G304 -- path is constrained under the user's config root by configPath
	data, err := os.ReadFile(path) //nolint:gosec // path validated by configPath, not raw user input
	if err != nil {
		return nil, fmt.Errorf("no registries config found: %w", err)
	}
	var cfg registriesConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("no registries config found: %w", err)
	}
	if len(cfg.Registries) == 0 {
		return nil, fmt.Errorf("no registries config found")
	}
	return &cfg, nil
}

// loadRegistriesConfig reads registries.json across candidate config directories
// in priority order (host binary first, then defaultBinaryName), merging entries
// so host-specific entries take precedence while falling back for registries
// defined only in defaultBinaryName's config.
func loadRegistriesConfig(binaryName string) (*registriesConfig, error) {
	merged := &registriesConfig{
		Registries: make(map[string]registryEntry),
	}
	var lastErr error
	for _, app := range candidateConfigApps(binaryName) {
		cfg, err := loadAppRegistriesConfig(app)
		if err != nil {
			lastErr = err
			continue
		}
		for reg, entry := range cfg.Registries {
			if existing, exists := merged.Registries[reg]; !exists {
				merged.Registries[reg] = entry
			} else {
				if existing.Username == "" && entry.Username != "" {
					existing.Username = entry.Username
				}
				if existing.ContainerAuthFile == "" && entry.ContainerAuthFile != "" {
					existing.ContainerAuthFile = entry.ContainerAuthFile
				}
				merged.Registries[reg] = existing
			}
		}
	}
	if len(merged.Registries) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("no registries config found")
	}
	return merged, nil
}

// readContainerAuth reads a Docker/Podman-format auth file and extracts
// credentials for the given registry.
func readContainerAuth(path, registry string) (authn.Authenticator, error) {
	//#nosec G304 -- path comes from local container/registry config files
	data, err := os.ReadFile(path) //nolint:gosec // path from local config, not user input
	if err != nil {
		return nil, err
	}
	var dc dockerConfig
	if err := json.Unmarshal(data, &dc); err != nil {
		return nil, err
	}

	// Try exact match, then with/without scheme.
	auth, ok := dc.Auths[registry]
	if !ok {
		auth, ok = dc.Auths["https://"+registry]
	}
	if !ok && registry == name.DefaultRegistry {
		auth, ok = dc.Auths["docker.io"]
		if !ok {
			auth, ok = dc.Auths["https://index.docker.io/v1/"]
		}
	}
	if !ok || auth.Auth == "" {
		return nil, nil
	}

	decoded, err := base64.StdEncoding.DecodeString(auth.Auth)
	if err != nil {
		return nil, err
	}

	parts := strings.SplitN(string(decoded), ":", 2)
	if len(parts) != 2 {
		return nil, nil
	}

	return &authn.Basic{Username: parts[0], Password: parts[1]}, nil
}

// sanitizeBinaryName validates a host CLI binary name for use as a single
// config-directory path segment. Empty names, names longer than 64 bytes, names
// starting with '.' or '-', names containing '..', or names with any byte
// outside [a-zA-Z0-9._-] fall back to defaultBinaryName.
func sanitizeBinaryName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 64 {
		return defaultBinaryName
	}
	if trimmed[0] == '.' || trimmed[0] == '-' {
		return defaultBinaryName
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, `/\`) {
		return defaultBinaryName
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return defaultBinaryName
		}
	}
	return trimmed
}

// candidateConfigApps returns the ordered config subdirectory names to check
// for a given host binary name (host binary first when distinct, then defaultBinaryName).
func candidateConfigApps(binaryName string) []string {
	app := sanitizeBinaryName(binaryName)
	if app == defaultBinaryName {
		return []string{defaultBinaryName}
	}
	return []string{app, defaultBinaryName}
}

// configBaseDir resolves the base config root directory ($XDG_CONFIG_HOME,
// %LOCALAPPDATA% on Windows, or ~/.config).
func configBaseDir() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Clean(xdg)
	}
	if runtime.GOOS == "windows" {
		if appdata := os.Getenv("LOCALAPPDATA"); appdata != "" {
			return filepath.Clean(appdata)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Clean(filepath.Join(home, ".config"))
}

// configPath returns the path to filename inside appName's config directory,
// verifying that the resulting path remains strictly inside the base config root.
func configPath(appName, filename string) string {
	if filename == "" || filepath.Base(filename) != filename || filename == "." || filename == ".." {
		return ""
	}
	app := sanitizeBinaryName(appName)
	base := configBaseDir()
	if base == "" || base == "." {
		return ""
	}
	base = filepath.Clean(base)
	full := filepath.Join(base, app, filename)
	if !strings.HasPrefix(full, base+string(filepath.Separator)) {
		return ""
	}
	return full
}

// scafctlAuthFilePaths returns candidate paths for container auth files.
func scafctlAuthFilePaths() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	paths := []string{
		filepath.Join(home, ".config", "containers", "auth.json"),
	}
	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
		paths = append(paths, filepath.Join(xdg, "containers", "auth.json"))
	}
	return paths
}

// --- host config: resolve registry -> auth handler from config.yaml ---

// registryHandlerMapping holds a resolved registry-to-handler mapping from config.yaml.
type registryHandlerMapping struct {
	Handler  string
	Username string
}

// hostConfig represents the auth-relevant portion of config.yaml.
type hostConfig struct {
	Auth struct {
		CustomOAuth2 []customOAuth2Entry `yaml:"customOAuth2"`
	} `yaml:"auth"`
}

type customOAuth2Entry struct {
	Name             string `yaml:"name"`
	Registry         string `yaml:"registry"`
	RegistryUsername string `yaml:"registryUsername"`
}

// lookupRegistryHandler checks candidate config.yaml files (host binary first,
// then defaultBinaryName) for a customOAuth2 entry whose registry field matches
// the target. This maps custom registries (e.g., registry.example.com) to their
// auth handler (e.g., custom-registry).
func lookupRegistryHandler(binaryName, registry string) *registryHandlerMapping {
	for _, app := range candidateConfigApps(binaryName) {
		cfgPath := configPath(app, "config.yaml")
		if cfgPath == "" {
			continue
		}
		//#nosec G304 -- cfgPath is constrained under the user's config root by configPath
		data, err := os.ReadFile(cfgPath) //nolint:gosec // path validated by configPath, not raw user input
		if err != nil {
			continue
		}
		var cfg hostConfig
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			continue
		}
		for _, entry := range cfg.Auth.CustomOAuth2 {
			if entry.Registry == registry && entry.Name != "" {
				return &registryHandlerMapping{
					Handler:  entry.Name,
					Username: entry.RegistryUsername,
				}
			}
		}
	}
	return nil
}

// --- helpers ---

// detectAuthHandler returns the auth handler for a known registry.
// Returns (handler, true) if the registry is in the well-known map
// (handler may be "" meaning "no handler needed, use anonymous").
// Returns ("", false) if the registry is unknown.
func detectAuthHandler(registry string) (string, bool) {
	if h, ok := registryAuthHandlers[registry]; ok {
		return h, true
	}
	for suffix, handler := range registryAuthHandlers {
		if handler != "" && strings.HasSuffix(registry, "."+suffix) {
			return handler, true
		}
	}
	return "", false
}

func defaultScopeForHandler(handler string) string {
	switch handler {
	case "github":
		return "read:packages,write:packages"
	case "gcp":
		return "https://www.googleapis.com/auth/cloud-platform"
	default:
		return ""
	}
}

// buildKeychain constructs a multi-keychain with priority:
//  1. Explicit credentials from settings (username/password)
//  2. scafctl credential store (per-registry creds from catalog login)
//  3. Default Docker/Podman keychain (~/.docker/config.json)
//  4. Host auth token via broker (scafctl solution context)
//
// The host broker is last because it returns handler-scoped tokens (e.g.,
// a GitHub token) that may not match the target registry's account. Per-
// registry credentials from the credential store or Docker config are more
// specific and should take precedence.
//
// Anonymous access works naturally: if none of the keychains return
// credentials for a registry, go-containerregistry falls through to
// anonymous. Public registries (e.g., registry.redhat.io, quay.io
// public repos) work without any login.
func buildKeychain(ctx context.Context, binaryName, registryHost, username, password, authHandler, scope string) authn.Keychain {
	var keychains []authn.Keychain

	// Priority 1: Explicit credentials from settings.
	if username != "" && password != "" {
		keychains = append(keychains, newStaticKeychain(registryHost, username, password))
	}

	// Priority 2: Host CLI / scafctl credential store.
	keychains = append(keychains, &scafctlKeychain{
		binaryName: binaryName,
	})

	// Priority 3: Docker/Podman config (~/.docker/config.json).
	keychains = append(keychains, authn.DefaultKeychain)

	// Priority 4: Host auth token (from scafctl solution context).
	if ctx != nil {
		keychains = append(keychains, &hostKeychain{
			ctx:        ctx,
			binaryName: binaryName,
			handler:    authHandler,
			scope:      scope,
			username:   username,
		})
	}

	return authn.NewMultiKeychain(keychains...)
}

// getSettingString extracts a string value from a json.RawMessage settings map.
func getSettingString(settings map[string]json.RawMessage, key string) string {
	raw, ok := settings[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// getSettingBool extracts a boolean value from a json.RawMessage settings map.
func getSettingBool(settings map[string]json.RawMessage, key string) bool {
	raw, ok := settings[key]
	if !ok {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false
	}
	return b
}
