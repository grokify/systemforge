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
