package systemauth

import (
	"errors"
	"testing"
)

func TestBillingSellerConfig(t *testing.T) {
	const key, code = "sk_test_example", "txcd_10103000"
	for _, tt := range []struct {
		name string
		b    BillingConfig
		ok   bool
	}{
		{"free mode", BillingConfig{}, true},
		{"free mode with a seller", BillingConfig{Seller: BillingSellerSelf}, true},
		{"free mode with an unknown seller", BillingConfig{Seller: "link"}, false},
		{"the default seller", BillingConfig{StripeSecretKey: key, TaxCode: code}, true},
		{"the stripe seller", BillingConfig{StripeSecretKey: key, Seller: BillingSellerStripe, TaxCode: code}, true},
		{"the default seller without a tax code", BillingConfig{StripeSecretKey: key}, false},
		{"the stripe seller without a tax code", BillingConfig{StripeSecretKey: key, Seller: BillingSellerStripe}, false},
		{"self", BillingConfig{StripeSecretKey: key, Seller: BillingSellerSelf}, true},
		{"self with a tax code", BillingConfig{StripeSecretKey: key, Seller: BillingSellerSelf, TaxCode: code}, true},
	} {
		tt.b.StripeWebhookSecrets = []string{"whsec_example"}
		err := tt.b.validate(&Config{Console: &ConsoleConfig{}})
		if tt.ok && err != nil || !tt.ok && !errors.Is(err, ErrInvalidBillingConfig) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

func TestBillingPortalAndAppConfig(t *testing.T) {
	app := func(name, url string) BillingConfig {
		return BillingConfig{App: &BillingAppConfig{Name: name, URL: url}}
	}
	portal := func(privacy, terms string) BillingConfig {
		return BillingConfig{Portal: BillingPortalConfig{PrivacyURL: privacy, TermsURL: terms}}
	}
	for _, tt := range []struct {
		name string
		b    BillingConfig
		ok   bool
	}{
		{"an app", app("Boards", "https://app.example.com/"), true},
		{"a local app", app("Boards", "http://app.localhost:8080/"), true},
		{"a local address", app("Boards", "http://127.0.0.1:8080/"), true},
		{"an app over http", app("Boards", "http://app.example.com/"), false},
		{"an app with no name", app(" ", "https://app.example.com/"), false},
		{"an app with no address", app("Boards", ""), false},
		{"a path", app("Boards", "/app"), false},
		{"another scheme", app("Boards", "javascript:alert(1)"), false},
		{"another scheme on this machine", app("Boards", "ftp://localhost/"), false},
		{"a user name", app("Boards", "https://user@app.example.com/"), false},
		{"a host that only looks local", app("Boards", "http://localhost.example.com/"), false},
		{"policies", portal("https://example.com/privacy", "https://example.com/terms"), true},
		{"a policy over http", portal("http://example.com/privacy", ""), false},
		{"local terms", portal("", "http://localhost/terms"), false},
	} {
		err := tt.b.validate(&Config{Console: &ConsoleConfig{}})
		if tt.ok && err != nil || !tt.ok && !errors.Is(err, ErrInvalidBillingConfig) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}
