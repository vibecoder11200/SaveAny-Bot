//go:build !no_jsparser

package js

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MoeForge/moejs"
	"github.com/krau/SaveAny-Bot/config"
)

// withPluginDir points the parser plugin directory at a temporary directory
// for the test and restores the global config afterwards.
func withPluginDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	original := config.C()
	t.Cleanup(func() { config.Set(original) })
	cfg := config.C()
	cfg.Parser.PluginDirs = []string{dir}
	config.Set(cfg)
	return dir
}

func TestAddPluginPersistsDigest(t *testing.T) {
	dir := withPluginDir(t)
	code := "// a parser plugin\n"

	digest, err := AddPlugin(t.Context(), code, "example.js")
	if err != nil {
		t.Fatalf("AddPlugin: %v", err)
	}
	sum := sha256.Sum256([]byte(code))
	want := hex.EncodeToString(sum[:])
	if digest != want {
		t.Fatalf("digest = %s, want %s", digest, want)
	}
	written, err := os.ReadFile(filepath.Join(dir, "example.js"))
	if err != nil {
		t.Fatalf("plugin file: %v", err)
	}
	if string(written) != code {
		t.Fatalf("plugin file = %q, want %q", written, code)
	}
	recorded, err := os.ReadFile(filepath.Join(dir, "example.js"+digestFileSuffix))
	if err != nil {
		t.Fatalf("digest file: %v", err)
	}
	if strings.TrimSpace(string(recorded)) != want {
		t.Fatalf("recorded digest = %q, want %q", recorded, want)
	}
}

func TestLoadPluginsRecordsDigest(t *testing.T) {
	dir := withPluginDir(t)
	code := []byte("// pre-existing plugin\n")
	pluginPath := filepath.Join(dir, "existing.js")
	if err := os.WriteFile(pluginPath, code, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := LoadPlugins(t.Context(), dir); err != nil {
		t.Fatalf("LoadPlugins: %v", err)
	}
	recorded, err := os.ReadFile(pluginPath + digestFileSuffix)
	if err != nil {
		t.Fatalf("digest file: %v", err)
	}
	sum := sha256.Sum256(code)
	if strings.TrimSpace(string(recorded)) != hex.EncodeToString(sum[:]) {
		t.Fatalf("recorded digest = %q, want the plugin SHA-256", recorded)
	}
}

func TestGhttpDeniesNonPublicDestinations(t *testing.T) {
	rt := moejs.NewRuntime(moejs.Options{})
	get, ok := jsGhttp(rt, new(pluginEgress))["get"].(moejs.NativeFunc)
	if !ok {
		t.Fatal("ghttp.get is not a native function")
	}
	for _, target := range []string{
		"http://127.0.0.1:8080/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.1.2.3/file",
		"http://192.168.1.10/",
	} {
		arg, err := rt.FromGo(target)
		if err != nil {
			t.Fatalf("FromGo(%q): %v", target, err)
		}
		value, err := get(nil, moejs.Undefined(), []moejs.Value{arg})
		if err != nil {
			t.Fatalf("get(%q): %v", target, err)
		}
		result, err := rt.ToGo(value)
		if err != nil {
			t.Fatalf("ToGo(%q): %v", target, err)
		}
		if _, ok := result.(string); ok {
			t.Fatalf("get(%q) returned a body, want an egress error", target)
		}
		fields, ok := result.(map[string]any)
		if !ok {
			t.Fatalf("get(%q) result type = %T, want map[string]any", target, result)
		}
		message, _ := fields["error"].(string)
		if !strings.Contains(message, "denied") {
			t.Fatalf("get(%q) error = %q, want an egress denial", target, message)
		}
	}
}

func TestPluginEgressAllowlist(t *testing.T) {
	egress := new(pluginEgress)
	egress.SetAllowHosts([]string{"media.internal", "*.example.com"})
	cases := map[string]bool{
		"media.internal": true,
		"a.example.com":  true,
		"example.com":    true,
		"8.8.8.8":        false,
		"other.internal": false,
	}
	for host, want := range cases {
		if got := egress.AllowsHost(host); got != want {
			t.Errorf("AllowsHost(%q) = %v, want %v", host, got, want)
		}
	}
}
