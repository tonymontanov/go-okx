/*
FILE: config_test.go

DESCRIPTION:
Unit tests for Config.withDefaults(). The main focus is Demo flag behavior:
when Demo=true WS endpoints are automatically switched to wspap.okx.com,
except when the user explicitly set a URL. The default WS URLs are the
documented ones (no port, i.e. 443; OKX retires port 8443).
*/

package okx

import (
	"strings"
	"testing"
)

func TestWithDefaults_DemoSwitchesWsEndpoints(t *testing.T) {
	var cfg Config = Config{Demo: true}.withDefaults()
	if cfg.WS.PublicURL != DemoWsPublicURL {
		t.Fatalf("PublicURL: got %q, want %q", cfg.WS.PublicURL, DemoWsPublicURL)
	}
	if cfg.WS.PrivateURL != DemoWsPrivateURL {
		t.Fatalf("PrivateURL: got %q, want %q", cfg.WS.PrivateURL, DemoWsPrivateURL)
	}
	if cfg.WS.BusinessURL != DemoWsBusinessURL {
		t.Fatalf("BusinessURL: got %q, want %q", cfg.WS.BusinessURL, DemoWsBusinessURL)
	}
}

func TestWithDefaults_ProdEndpointsByDefault(t *testing.T) {
	var cfg Config = Config{}.withDefaults()
	if cfg.WS.PublicURL != DefaultWsPublicURL {
		t.Fatalf("PublicURL: got %q, want %q", cfg.WS.PublicURL, DefaultWsPublicURL)
	}
	if cfg.WS.PrivateURL != DefaultWsPrivateURL {
		t.Fatalf("PrivateURL: got %q, want %q", cfg.WS.PrivateURL, DefaultWsPrivateURL)
	}
}

func TestWithDefaults_ExplicitWsUrlsOverrideDemo(t *testing.T) {
	const custom string = "wss://custom.test/ws/v5/public"
	var cfg Config = Config{
		Demo: true,
		WS:   WsConfig{PublicURL: custom},
	}.withDefaults()
	if cfg.WS.PublicURL != custom {
		t.Fatalf("explicit PublicURL must be preserved, got %q", cfg.WS.PublicURL)
	}
	// private should still fall back to Demo
	if cfg.WS.PrivateURL != DemoWsPrivateURL {
		t.Fatalf("PrivateURL should fall back to demo, got %q", cfg.WS.PrivateURL)
	}
}

// The default WS endpoints are the addresses of the OKX API docs ("Production
// Trading Services" / "Demo Trading Services"): no explicit port, i.e. 443.
// OKX retires port 8443 (notice code 64010).
func TestDefaultWsEndpoints_DocumentedAddressesOnPort443(t *testing.T) {
	var cases = []struct {
		name string
		got  string
		want string
	}{
		{"DefaultWsPublicURL", DefaultWsPublicURL, "wss://ws.okx.com/ws/v5/public"},
		{"DefaultWsPrivateURL", DefaultWsPrivateURL, "wss://ws.okx.com/ws/v5/private"},
		{"DefaultWsBusinessURL", DefaultWsBusinessURL, "wss://ws.okx.com/ws/v5/business"},
		{"DemoWsPublicURL", DemoWsPublicURL, "wss://wspap.okx.com/ws/v5/public"},
		{"DemoWsPrivateURL", DemoWsPrivateURL, "wss://wspap.okx.com/ws/v5/private"},
		{"DemoWsBusinessURL", DemoWsBusinessURL, "wss://wspap.okx.com/ws/v5/business"},
	}
	var i int
	for i = 0; i < len(cases); i++ {
		if cases[i].got != cases[i].want {
			t.Errorf("%s: got %q, want %q", cases[i].name, cases[i].got, cases[i].want)
		}
		if strings.Contains(cases[i].got, ":8443") {
			t.Errorf("%s: %q still points at port 8443", cases[i].name, cases[i].got)
		}
	}

	var cfg Config = Config{}.withDefaults()
	if cfg.WS.PublicURL != "wss://ws.okx.com/ws/v5/public" || cfg.WS.PrivateURL != "wss://ws.okx.com/ws/v5/private" {
		t.Fatalf("withDefaults prod: public %q, private %q", cfg.WS.PublicURL, cfg.WS.PrivateURL)
	}
	cfg = Config{Demo: true}.withDefaults()
	if cfg.WS.PublicURL != "wss://wspap.okx.com/ws/v5/public" || cfg.WS.PrivateURL != "wss://wspap.okx.com/ws/v5/private" {
		t.Fatalf("withDefaults demo: public %q, private %q", cfg.WS.PublicURL, cfg.WS.PrivateURL)
	}
}
