package oci

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStaticKeychain_Resolve(t *testing.T) {
	kc := newStaticKeychain("ghcr.io", "user", "pass")

	t.Run("matching registry", func(t *testing.T) {
		reg, err := name.NewRegistry("ghcr.io")
		require.NoError(t, err)
		auth, err := kc.Resolve(reg)
		require.NoError(t, err)
		assert.NotEqual(t, authn.Anonymous, auth)
	})

	t.Run("non-matching registry", func(t *testing.T) {
		reg, err := name.NewRegistry("ecr.io")
		require.NoError(t, err)
		auth, err := kc.Resolve(reg)
		require.NoError(t, err)
		assert.Equal(t, authn.Anonymous, auth)
	})
}

func TestStaticKeychain_EmptyRegistry(t *testing.T) {
	kc := &staticKeychain{registry: "", auth: &authn.Basic{Username: "x", Password: "y"}}
	reg, err := name.NewRegistry("anything.io")
	require.NoError(t, err)
	auth, err := kc.Resolve(reg)
	require.NoError(t, err)
	assert.Equal(t, authn.Anonymous, auth)
}

func TestBuildKeychain_WithCredentials(t *testing.T) {
	kc := buildKeychain(context.Background(), "", "ghcr.io", "user", "token", "", "")
	assert.NotNil(t, kc)
}

func TestBuildKeychain_WithoutCredentials(t *testing.T) {
	kc := buildKeychain(context.Background(), "", "", "", "", "", "")
	assert.NotNil(t, kc)
}

func TestScafctlKeychain_Resolve(t *testing.T) {
	// Create a temp directory simulating scafctl config.
	tmpDir := t.TempDir()

	// Write a container auth file.
	authFile := filepath.Join(tmpDir, "auth.json")
	creds := base64.StdEncoding.EncodeToString([]byte("testuser:testtoken"))
	dc := dockerConfig{
		Auths: map[string]dockerAuth{
			"ghcr.io": {Auth: creds},
		},
	}
	data, err := json.Marshal(dc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(authFile, data, 0o600))

	// Write registries.json pointing to it.
	regFile := filepath.Join(tmpDir, "registries.json")
	rc := registriesConfig{
		Registries: map[string]registryEntry{
			"ghcr.io": {
				Username:          "testuser",
				ContainerAuthFile: authFile,
			},
		},
	}
	data, err = json.Marshal(rc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(regFile, data, 0o600))

	// Override config path via XDG_CONFIG_HOME.
	t.Setenv("XDG_CONFIG_HOME", tmpDir)

	// Isolate from any real host credentials (e.g. ~/.config/containers/auth.json
	// or $XDG_RUNTIME_DIR/containers/auth.json) so "unknown registry" cases can't
	// pick up creds that happen to exist on the machine running the test.
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)
	t.Setenv("XDG_RUNTIME_DIR", "")

	// Rename "scafctl" subdir structure — configPath expects <xdg>/scafctl/registries.json.
	scafctlDir := filepath.Join(tmpDir, "scafctl")
	require.NoError(t, os.MkdirAll(scafctlDir, 0o750))
	require.NoError(t, os.Rename(regFile, filepath.Join(scafctlDir, "registries.json")))

	kc := &scafctlKeychain{}

	t.Run("known registry returns credentials", func(t *testing.T) {
		reg, err := name.NewRegistry("ghcr.io")
		require.NoError(t, err)
		auth, err := kc.Resolve(reg)
		require.NoError(t, err)
		assert.NotEqual(t, authn.Anonymous, auth)

		// Verify it's the right creds.
		authCfg, err := auth.Authorization()
		require.NoError(t, err)
		assert.Equal(t, "testuser", authCfg.Username)
		assert.Equal(t, "testtoken", authCfg.Password)
	})

	t.Run("unknown registry returns anonymous", func(t *testing.T) {
		reg, err := name.NewRegistry("registry.redhat.io")
		require.NoError(t, err)
		auth, err := kc.Resolve(reg)
		require.NoError(t, err)
		assert.Equal(t, authn.Anonymous, auth)
	})
}

func TestScafctlKeychain_NoConfig(t *testing.T) {
	// Point to a non-existent config dir and home to prevent finding
	// real container auth files on the test machine.
	t.Setenv("XDG_CONFIG_HOME", "/nonexistent/path")
	t.Setenv("USERPROFILE", "/nonexistent/home")
	t.Setenv("HOME", "/nonexistent/home")
	t.Setenv("XDG_RUNTIME_DIR", "")

	kc := &scafctlKeychain{}
	reg, err := name.NewRegistry("ghcr.io")
	require.NoError(t, err)
	auth, err := kc.Resolve(reg)
	require.NoError(t, err)
	assert.Equal(t, authn.Anonymous, auth)
}

func TestDetectAuthHandler(t *testing.T) {
	tests := []struct {
		registry string
		handler  string
		known    bool
	}{
		{"ghcr.io", "github", true},
		{"gcr.io", "gcp", true},
		{"us-docker.pkg.dev", "gcp", true},
		{"myacr.azurecr.io", "entra", true},
		{"registry.redhat.io", "", false},
		{"quay.io", "", false},
		{"docker.io", "", true},
		{"index.docker.io", "", true},
		{"registry-1.docker.io", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.registry, func(t *testing.T) {
			handler, known := detectAuthHandler(tt.registry)
			assert.Equal(t, tt.handler, handler)
			assert.Equal(t, tt.known, known)
		})
	}
}

func TestReadContainerAuth_InvalidBase64(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "auth.json")
	dc := dockerConfig{
		Auths: map[string]dockerAuth{
			"ghcr.io": {Auth: "not-valid-base64!!!"},
		},
	}
	data, err := json.Marshal(dc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(tmpFile, data, 0o600))

	auth, err := readContainerAuth(tmpFile, "ghcr.io")
	assert.Error(t, err)
	assert.Nil(t, auth)
}

func TestHostKeychain_NoHostClient(t *testing.T) {
	// When no host client is in context, hostKeychain should return anonymous.
	kc := &hostKeychain{
		ctx:     context.Background(),
		handler: "github",
		scope:   "read:packages",
	}
	reg, err := name.NewRegistry("ghcr.io")
	require.NoError(t, err)
	auth, err := kc.Resolve(reg)
	require.NoError(t, err)
	assert.Equal(t, authn.Anonymous, auth)
}

func TestHostKeychain_AutoDetectHandler(t *testing.T) {
	// When handler is empty, it should detect from registry and still return anonymous (no host client).
	kc := &hostKeychain{
		ctx: context.Background(),
	}
	reg, err := name.NewRegistry("ghcr.io")
	require.NoError(t, err)
	auth, err := kc.Resolve(reg)
	require.NoError(t, err)
	assert.Equal(t, authn.Anonymous, auth)
}

func TestDefaultScopeForHandler(t *testing.T) {
	assert.Equal(t, "read:packages,write:packages", defaultScopeForHandler("github"))
	assert.Equal(t, "https://www.googleapis.com/auth/cloud-platform", defaultScopeForHandler("gcp"))
	assert.Empty(t, defaultScopeForHandler("unknown"))
}

func TestConfigPath_XDGOverride(t *testing.T) {
	// When XDG_CONFIG_HOME is set, it takes priority over HOME.
	t.Setenv("XDG_CONFIG_HOME", "/custom/config")
	assert.Equal(t, filepath.Join("/custom/config", "scafctl", "registries.json"), configPath("scafctl", "registries.json"))
	assert.Equal(t, filepath.Join("/custom/config", "mycli", "registries.json"), configPath("mycli", "registries.json"))
	assert.Equal(t, filepath.Join("/custom/config", "scafctl", "registries.json"), configPath("../evil", "registries.json"))
	assert.Empty(t, configPath("mycli", "../secret"))
	assert.Empty(t, configPath("mycli", ""))
}

func TestConfigPath_HomeFallback(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("LOCALAPPDATA", "")

	assert.Equal(t, filepath.Join(homeDir, ".config", "scafctl", "registries.json"), configPath("", "registries.json"))
	assert.Equal(t, filepath.Join(homeDir, ".config", "mycli", "config.yaml"), configPath("mycli", "config.yaml"))
}

func TestSanitizeBinaryName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"empty defaults to scafctl", "", "scafctl"},
		{"whitespace only defaults to scafctl", "   \t\n ", "scafctl"},
		{"default name preserved", "scafctl", "scafctl"},
		{"embedder name preserved", "mycli", "mycli"},
		{"surrounding whitespace trimmed", "  mycli  ", "mycli"},
		{"allowed punctuation", "my-cli_v2.1", "my-cli_v2.1"},
		{"max length 64 allowed", strings.Repeat("a", 64), strings.Repeat("a", 64)},
		{"length 65 rejected", strings.Repeat("a", 65), "scafctl"},
		{"leading dot rejected", ".hidden", "scafctl"},
		{"leading dash rejected", "-flag", "scafctl"},
		{"dot-dot rejected", "..", "scafctl"},
		{"embedded dot-dot rejected", "my..cli", "scafctl"},
		{"unix traversal rejected", "../evil", "scafctl"},
		{"windows traversal rejected", `..\evil`, "scafctl"},
		{"forward slash rejected", "a/b", "scafctl"},
		{"backslash rejected", `a\b`, "scafctl"},
		{"space in middle rejected", "my cli", "scafctl"},
		{"null byte rejected", "my\x00cli", "scafctl"},
		{"special symbol rejected", "my$cli", "scafctl"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sanitizeBinaryName(tt.input))
		})
	}
}

func TestCandidateConfigApps(t *testing.T) {
	assert.Equal(t, []string{"scafctl"}, candidateConfigApps(""))
	assert.Equal(t, []string{"scafctl"}, candidateConfigApps("scafctl"))
	assert.Equal(t, []string{"scafctl"}, candidateConfigApps("../evil"))
	assert.Equal(t, []string{"mycli", "scafctl"}, candidateConfigApps("mycli"))
	assert.Equal(t, []string{"mycli", "scafctl"}, candidateConfigApps("  mycli  "))
}

func TestLoadRegistriesConfig_EdgeCases(t *testing.T) {
	t.Run("malformed JSON returns error", func(t *testing.T) {
		tmpDir := t.TempDir()
		scafctlDir := filepath.Join(tmpDir, "scafctl")
		require.NoError(t, os.MkdirAll(scafctlDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(scafctlDir, "registries.json"), []byte("{invalid"), 0o600))
		t.Setenv("XDG_CONFIG_HOME", tmpDir)

		cfg, err := loadRegistriesConfig("")
		require.Error(t, err)
		assert.Nil(t, cfg)
	})

	t.Run("empty registries map returns error", func(t *testing.T) {
		tmpDir := t.TempDir()
		scafctlDir := filepath.Join(tmpDir, "scafctl")
		require.NoError(t, os.MkdirAll(scafctlDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(scafctlDir, "registries.json"), []byte(`{"registries":{}}`), 0o600))
		t.Setenv("XDG_CONFIG_HOME", tmpDir)

		cfg, err := loadRegistriesConfig("")
		require.Error(t, err)
		assert.Nil(t, cfg)
	})

	t.Run("unconfigured other-cli config directory is ignored", func(t *testing.T) {
		tmpDir := t.TempDir()
		otherDir := filepath.Join(tmpDir, "other-cli")
		require.NoError(t, os.MkdirAll(otherDir, 0o750))
		require.NoError(t, os.WriteFile(
			filepath.Join(otherDir, "registries.json"),
			[]byte(`{"registries":{"registry.example.com":{"username":"u"}}}`),
			0o600,
		))
		t.Setenv("XDG_CONFIG_HOME", tmpDir)

		cfg, err := loadRegistriesConfig("")
		require.Error(t, err)
		assert.Nil(t, cfg)
	})

	t.Run("embedder binary name resolves first and falls back to scafctl", func(t *testing.T) {
		tmpDir := t.TempDir()
		mycliDir := filepath.Join(tmpDir, "mycli")
		scafctlDir := filepath.Join(tmpDir, "scafctl")
		require.NoError(t, os.MkdirAll(mycliDir, 0o750))
		require.NoError(t, os.MkdirAll(scafctlDir, 0o750))

		require.NoError(t, os.WriteFile(
			filepath.Join(mycliDir, "registries.json"),
			[]byte(`{"registries":{"ghcr.io":{"username":"mycli-user"},"primary.example.com":{"username":"primary-user"}}}`),
			0o600,
		))
		require.NoError(t, os.WriteFile(
			filepath.Join(scafctlDir, "registries.json"),
			[]byte(`{"registries":{"ghcr.io":{"username":"scafctl-user"},"fallback.example.com":{"username":"fallback-user"}}}`),
			0o600,
		))
		t.Setenv("XDG_CONFIG_HOME", tmpDir)

		cfg, err := loadRegistriesConfig("mycli")
		require.NoError(t, err)
		assert.Equal(t, "mycli-user", cfg.Registries["ghcr.io"].Username)
		assert.Equal(t, "primary-user", cfg.Registries["primary.example.com"].Username)
		assert.Equal(t, "fallback-user", cfg.Registries["fallback.example.com"].Username)
	})

	t.Run("embedder binary name falls back when embedder config is absent", func(t *testing.T) {
		tmpDir := t.TempDir()
		scafctlDir := filepath.Join(tmpDir, "scafctl")
		require.NoError(t, os.MkdirAll(scafctlDir, 0o750))
		require.NoError(t, os.WriteFile(
			filepath.Join(scafctlDir, "registries.json"),
			[]byte(`{"registries":{"ghcr.io":{"username":"scafctl-user"}}}`),
			0o600,
		))
		t.Setenv("XDG_CONFIG_HOME", tmpDir)

		cfg, err := loadRegistriesConfig("mycli")
		require.NoError(t, err)
		assert.Equal(t, "scafctl-user", cfg.Registries["ghcr.io"].Username)
	})

	t.Run("partial registry entry backfills missing fields from fallback config", func(t *testing.T) {
		tmpDir := t.TempDir()
		mycliDir := filepath.Join(tmpDir, "mycli")
		scafctlDir := filepath.Join(tmpDir, "scafctl")
		require.NoError(t, os.MkdirAll(mycliDir, 0o750))
		require.NoError(t, os.MkdirAll(scafctlDir, 0o750))

		require.NoError(t, os.WriteFile(
			filepath.Join(mycliDir, "registries.json"),
			[]byte(`{"registries":{"ghcr.io":{"containerAuthFile":"/tmp/mycli-auth.json"}}}`),
			0o600,
		))
		require.NoError(t, os.WriteFile(
			filepath.Join(scafctlDir, "registries.json"),
			[]byte(`{"registries":{"ghcr.io":{"username":"scafctl-user","containerAuthFile":"/tmp/scafctl-auth.json"}}}`),
			0o600,
		))
		t.Setenv("XDG_CONFIG_HOME", tmpDir)

		cfg, err := loadRegistriesConfig("mycli")
		require.NoError(t, err)
		assert.Equal(t, "scafctl-user", cfg.Registries["ghcr.io"].Username)
		assert.Equal(t, "/tmp/mycli-auth.json", cfg.Registries["ghcr.io"].ContainerAuthFile)
	})
}

func TestScafctlKeychain_EmbedderBinaryPrecedenceAndFallback(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)
	t.Setenv("XDG_RUNTIME_DIR", "")

	writeAuth := func(filename, registry, user, pass string) string {
		p := filepath.Join(tmpDir, filename)
		creds := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		data, err := json.Marshal(dockerConfig{
			Auths: map[string]dockerAuth{registry: {Auth: creds}},
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p, data, 0o600))
		return p
	}

	mycliAuth := writeAuth("mycli-auth.json", "ghcr.io", "mycli-user", "mycli-token")
	scafctlAuth := writeAuth("scafctl-auth.json", "ghcr.io", "scafctl-user", "scafctl-token")
	fallbackAuth := writeAuth("fallback-auth.json", "registry.example.com", "fallback-user", "fallback-token")

	mycliDir := filepath.Join(tmpDir, "mycli")
	scafctlDir := filepath.Join(tmpDir, "scafctl")
	require.NoError(t, os.MkdirAll(mycliDir, 0o750))
	require.NoError(t, os.MkdirAll(scafctlDir, 0o750))

	mycliRC, err := json.Marshal(registriesConfig{
		Registries: map[string]registryEntry{
			"ghcr.io": {Username: "mycli-user", ContainerAuthFile: mycliAuth},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(mycliDir, "registries.json"), mycliRC, 0o600))

	scafctlRC, err := json.Marshal(registriesConfig{
		Registries: map[string]registryEntry{
			"ghcr.io":              {Username: "scafctl-user", ContainerAuthFile: scafctlAuth},
			"registry.example.com": {Username: "fallback-user", ContainerAuthFile: fallbackAuth},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(scafctlDir, "registries.json"), scafctlRC, 0o600))

	kc := &scafctlKeychain{binaryName: "mycli"}

	t.Run("prefers embedder registries.json over scafctl", func(t *testing.T) {
		reg, err := name.NewRegistry("ghcr.io")
		require.NoError(t, err)
		auth, err := kc.Resolve(reg)
		require.NoError(t, err)
		cfg, err := auth.Authorization()
		require.NoError(t, err)
		assert.Equal(t, "mycli-user", cfg.Username)
		assert.Equal(t, "mycli-token", cfg.Password)
	})

	t.Run("falls back to scafctl registries.json when registry absent in embedder config", func(t *testing.T) {
		reg, err := name.NewRegistry("registry.example.com")
		require.NoError(t, err)
		auth, err := kc.Resolve(reg)
		require.NoError(t, err)
		cfg, err := auth.Authorization()
		require.NoError(t, err)
		assert.Equal(t, "fallback-user", cfg.Username)
		assert.Equal(t, "fallback-token", cfg.Password)
	})

	t.Run("falls back to scafctl registries.json when embedder directory absent", func(t *testing.T) {
		require.NoError(t, os.RemoveAll(mycliDir))
		reg, err := name.NewRegistry("ghcr.io")
		require.NoError(t, err)
		auth, err := kc.Resolve(reg)
		require.NoError(t, err)
		cfg, err := auth.Authorization()
		require.NoError(t, err)
		assert.Equal(t, "scafctl-user", cfg.Username)
		assert.Equal(t, "scafctl-token", cfg.Password)
	})
}

func TestLookupRegistryHandler(t *testing.T) {
	// Create a temp dir with a config.yaml containing customOAuth2 entries.
	tmpDir := t.TempDir()
	scafctlDir := filepath.Join(tmpDir, "scafctl")
	require.NoError(t, os.MkdirAll(scafctlDir, 0o750))

	configYAML := `auth:
  customOAuth2:
    - name: custom-registry
      registry: registry.example.com
      registryUsername: $oauthtoken
    - name: harbor-registry
      registry: harbor.example.com
      registryUsername: robot$ci
`
	require.NoError(t, os.WriteFile(filepath.Join(scafctlDir, "config.yaml"), []byte(configYAML), 0o600))

	// Point configPath to our temp dir.
	t.Setenv("XDG_CONFIG_HOME", tmpDir)

	t.Run("known custom registry", func(t *testing.T) {
		mapping := lookupRegistryHandler("", "registry.example.com")
		require.NotNil(t, mapping)
		assert.Equal(t, "custom-registry", mapping.Handler)
		assert.Equal(t, "$oauthtoken", mapping.Username)
	})

	t.Run("second custom registry", func(t *testing.T) {
		mapping := lookupRegistryHandler("", "harbor.example.com")
		require.NotNil(t, mapping)
		assert.Equal(t, "harbor-registry", mapping.Handler)
		assert.Equal(t, "robot$ci", mapping.Username)
	})

	t.Run("unknown registry returns nil", func(t *testing.T) {
		mapping := lookupRegistryHandler("", "unknown.example.com")
		assert.Nil(t, mapping)
	})

	t.Run("well-known registry not in customOAuth2 returns nil", func(t *testing.T) {
		mapping := lookupRegistryHandler("", "ghcr.io")
		assert.Nil(t, mapping)
	})

	t.Run("embedder config.yaml takes precedence and falls back to scafctl", func(t *testing.T) {
		mycliDir := filepath.Join(tmpDir, "mycli")
		require.NoError(t, os.MkdirAll(mycliDir, 0o750))
		mycliYAML := `auth:
  customOAuth2:
    - name: mycli-handler
      registry: registry.example.com
      registryUsername: mycli-user
`
		require.NoError(t, os.WriteFile(filepath.Join(mycliDir, "config.yaml"), []byte(mycliYAML), 0o600))

		// Defined in both -> mycli wins.
		mapping := lookupRegistryHandler("mycli", "registry.example.com")
		require.NotNil(t, mapping)
		assert.Equal(t, "mycli-handler", mapping.Handler)
		assert.Equal(t, "mycli-user", mapping.Username)

		// Defined only in scafctl -> falls back to scafctl.
		fallback := lookupRegistryHandler("mycli", "harbor.example.com")
		require.NotNil(t, fallback)
		assert.Equal(t, "harbor-registry", fallback.Handler)
		assert.Equal(t, "robot$ci", fallback.Username)

		// When mycli config.yaml is absent -> falls back to scafctl.
		require.NoError(t, os.RemoveAll(mycliDir))
		afterRemove := lookupRegistryHandler("mycli", "registry.example.com")
		require.NotNil(t, afterRemove)
		assert.Equal(t, "custom-registry", afterRemove.Handler)
		assert.Equal(t, "$oauthtoken", afterRemove.Username)
	})
}

func TestLookupRegistryHandler_NoConfig(t *testing.T) {
	// Point to an empty temp dir — no config.yaml exists.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	mapping := lookupRegistryHandler("mycli", "registry.example.com")
	assert.Nil(t, mapping)
}

func TestLookupRegistryHandler_MalformedYAML(t *testing.T) {
	tmpDir := t.TempDir()
	scafctlDir := filepath.Join(tmpDir, "scafctl")
	require.NoError(t, os.MkdirAll(scafctlDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(scafctlDir, "config.yaml"), []byte("not: [valid: yaml:"), 0o600))

	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	mapping := lookupRegistryHandler("mycli", "registry.example.com")
	assert.Nil(t, mapping)
}

func BenchmarkSanitizeBinaryName(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_ = sanitizeBinaryName("mycli")
	}
}
