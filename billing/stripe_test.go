package billing

import (
	"errors"
	"testing"

	"github.com/plexusone/payforge"
	payforgestripe "github.com/plexusone/payforge/stripe"
)

func TestNewStripe(t *testing.T) {
	spec := loadSpec(t)
	good := StripeConfig{
		SecretKey:       "sk_test_fake", //nolint:gosec // G101: a fake key for a test
		WebhookSecrets:  []string{"whsec_a", "whsec_b"},
		AllowedURLHosts: []string{"app.example.com"},
		Locker:          &payforge.MemoryLocker{},
		Seller:          payforgestripe.SellerSelf,
	}
	client, hook, err := NewStripe(spec, good)
	if err != nil {
		t.Fatal(err)
	}
	if client.Mode() != payforgestripe.ModeTest || hook.Mode != payforgestripe.ModeTest || len(hook.Secrets) != 2 {
		t.Fatalf("mode %s, reader %+v", client.Mode(), hook.Mode)
	}

	if client.Seller() != payforgestripe.SellerSelf {
		t.Errorf("seller = %s", client.Seller())
	}
	managed := good
	managed.Seller = ""
	managed.TaxCode = "txcd_10103000"
	if _, _, err := NewStripe(spec, managed); !errors.Is(err, payforgestripe.ErrSellerMarketplace) {
		t.Errorf("the default seller with a marketplace: %v", err)
	}
	plans := *spec
	plans.Marketplace, plans.Products = nil, nil
	if client, _, err = NewStripe(&plans, managed); err != nil || client.Seller() != payforgestripe.SellerStripe {
		t.Errorf("the default seller: %v", err)
	}
	managed.TaxCode = ""
	if _, _, err := NewStripe(&plans, managed); !errors.Is(err, payforgestripe.ErrTaxCode) {
		t.Errorf("the default seller without a tax code: %v", err)
	}

	if _, _, err := NewStripe(spec, StripeConfig{}); !errors.Is(err, payforge.ErrNotConfigured) {
		t.Fatalf("no key: %v", err)
	}
	for name, mutate := range map[string]func(*StripeConfig){
		"one webhook secret for a marketplace": func(c *StripeConfig) { c.WebhookSecrets = c.WebhookSecrets[:1] },
		"no allowed hosts":                     func(c *StripeConfig) { c.AllowedURLHosts = nil },
		"no locker":                            func(c *StripeConfig) { c.Locker = nil },
	} {
		cfg := good
		mutate(&cfg)
		if _, _, err := NewStripe(spec, cfg); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}
