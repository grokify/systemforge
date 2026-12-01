package billingcmd_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/plexusone/systemspec-pricingpackaging/pricingspec"

	"github.com/plexusone/systemforge/billing/billingcmd"
	"github.com/plexusone/systemforge/identity/systemauth"
	"github.com/plexusone/systemforge/identity/systemauthsvc"
)

func TestSyncInFreeModeSaysSo(t *testing.T) {
	spec, err := pricingspec.Load(strings.NewReader(`{"formatVersion":"1","app":"a","currency":"usd","defaultPlan":"free",
		"applications":[{"id":"a","name":"A"}],"tiers":[{"id":"free","name":"Free","rank":1}],
		"plans":[{"id":"free","name":"Free","tier":"free","selfServe":true}],
		"entitlements":[{"tier":"free","application":"a","seats":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	cmd := billingcmd.Command(func(context.Context) (*systemauthsvc.Config, *pricingspec.Spec, error) {
		return &systemauthsvc.Config{Billing: &systemauth.BillingConfig{}}, spec, nil
	})
	cmd.SetArgs([]string{"sync", "--dry-run"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, systemauthsvc.ErrBillingNotConfigured) {
		t.Fatalf("sync without a key: %v", err)
	}
}

const forwardSpec = `{"formatVersion":"1","app":"a","currency":"usd","defaultPlan":"free",
	"applications":[{"id":"a","name":"A"}],"tiers":[{"id":"free","name":"Free","rank":1},{"id":"pro","name":"Pro","rank":2}],
	"plans":[{"id":"free","name":"Free","tier":"free","selfServe":true},
		{"id":"pro","name":"Pro","tier":"pro","selfServe":true,"prices":[{"interval":"month","amountCents":900}]}],
	"entitlements":[{"tier":"free","application":"a","seats":1},{"tier":"pro","application":"a","seats":1}]}`

func runBilling(t *testing.T, b *systemauth.BillingConfig, args ...string) (string, error) {
	t.Helper()
	spec, err := pricingspec.Load(strings.NewReader(forwardSpec))
	if err != nil {
		t.Fatal(err)
	}
	cmd := billingcmd.Command(func(context.Context) (*systemauthsvc.Config, *pricingspec.Spec, error) {
		return &systemauthsvc.Config{Issuer: "https://auth.example.com/", Billing: b}, spec, nil
	})
	var out bytes.Buffer
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	err = cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestListenPrintsTheCommand(t *testing.T) {
	const key = "rk_test_do_not_print"
	for name, b := range map[string]*systemauth.BillingConfig{
		"no billing section": nil, "free mode": {}, "a test key": {StripeSecretKey: key, StripeWebhookSecrets: []string{"whsec_do_not_print"}},
	} {
		out, err := runBilling(t, b, "listen")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, want := range []string{"stripe listen --forward-to https://auth.example.com/billing/webhook --events ", "customer.subscription.updated", "subscription_schedule.updated"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in %s", name, want, out)
			}
		}
		if strings.Contains(out, "do_not_print") || strings.Contains(out, "account.updated") {
			t.Errorf("%s: %s", name, out)
		}
	}
	if out, err := runBilling(t, &systemauth.BillingConfig{StripeSecretKey: "rk_live_example"}, "listen"); err == nil || strings.Contains(out, "stripe listen") || strings.Contains(out, "rk_live") {
		t.Errorf("a live key: %q, %v", out, err)
	}
}

func TestCheckInFreeModeSaysSo(t *testing.T) {
	if _, err := runBilling(t, &systemauth.BillingConfig{}, "check"); !errors.Is(err, systemauthsvc.ErrBillingNotConfigured) {
		t.Fatalf("check without a key: %v", err)
	}
}
