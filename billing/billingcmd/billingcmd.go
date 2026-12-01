// Package billingcmd is the "billing" command a SystemAuth host adds to its
// CLI: it syncs the pricing spec's products and prices to the payment
// provider (ADR-021), and shows and sets the plans the operator sets by
// hand (ADR-022).
package billingcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	payforgestripe "github.com/plexusone/payforge/stripe"
	"github.com/plexusone/systemspec-pricingpackaging/pricingspec"
	"github.com/spf13/cobra"

	"github.com/plexusone/systemforge/identity/systemauthsvc"
)

// Load returns the host's SystemAuth configuration, with its secrets
// resolved, and its pricing spec. It runs when a command runs, after flags
// are parsed.
type Load func(ctx context.Context) (*systemauthsvc.Config, *pricingspec.Spec, error)

// ErrCheckFailed is returned by "check" when something is wrong, after it has
// printed what.
var ErrCheckFailed = errors.New("billing is not set up: see what is wrong above")

// Command returns "billing" with its "sync", "check", "listen" and "plan"
// subcommands.
func Command(load Load) *cobra.Command {
	billing := &cobra.Command{
		Use:   "billing",
		Short: "Manage billing at the payment provider",
	}
	var dryRun bool
	sync := &cobra.Command{
		Use:   "sync",
		Short: "Create or update the payment provider's products, prices and portal from the pricing spec",
		Long: `Create or update the payment provider's products, prices and customer portal
from the pricing spec, so checkout can sell its plans. Run it after changing a plan's price
or name. A price cannot change at the provider, so a changed amount makes a
new price; subscribers stay on the one they bought. With --dry-run it only
reports what it would change.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, spec, err := load(cmd.Context())
			if err != nil {
				return err
			}
			report, err := systemauthsvc.SyncPrices(cmd.Context(), cfg, spec, dryRun)
			if err != nil {
				return err
			}
			return printReport(cmd, report, payforgestripe.KeyMode(cfg.Billing.StripeSecretKey))
		},
	}
	sync.Flags().BoolVar(&dryRun, "dry-run", false, "Report what would change without changing anything")
	billing.AddCommand(sync, checkCmd(load), listenCmd(load), planCmd(load))
	return billing
}

func printReport(cmd *cobra.Command, r payforgestripe.SyncReport, mode payforgestripe.Mode) error {
	out := cmd.OutOrStdout()
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "ACTION\tKEY\tDETAIL"); err != nil {
		return err
	}
	for _, a := range r.Actions {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", a.Kind, a.Key, a.Detail); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	verdict := "in sync"
	switch {
	case r.Changed() && r.DryRun:
		verdict = "changes needed (dry run: nothing changed)"
	case r.Changed():
		verdict = "updated"
	}
	_, err := fmt.Fprintf(out, "%s mode: %s\n", mode, verdict)
	return err
}

func checkCmd(load Load) *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Report whether the payment provider's account is set up, without changing it",
		Long: `Report whether the payment provider's account is set up for the configuration
and the pricing spec: the products, prices and portal that sync keeps, what the
key may read, and whether the webhook endpoint is registered and has every event.
It changes nothing. An item that cannot be read is "unknown", which is not a
failure; the command fails when anything is "wrong".

It cannot tell whether the key may write, or whether Managed Payments is active.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, spec, err := load(cmd.Context())
			if err != nil {
				return err
			}
			report, err := systemauthsvc.CheckBilling(cmd.Context(), cfg, spec)
			if err != nil {
				return err
			}
			return printCheck(cmd, report)
		},
	}
}

func printCheck(cmd *cobra.Command, r payforgestripe.CheckReport) error {
	out := cmd.OutOrStdout()
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "STATUS\tITEM\tDETAIL"); err != nil {
		return err
	}
	for _, it := range r.Items {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", it.Status, it.Name, it.Detail); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if !r.OK() {
		if _, err := fmt.Fprintf(out, "%s mode: not set up\n", r.Mode); err != nil {
			return err
		}
		// What is wrong is printed, and usage would only bury it.
		cmd.SilenceUsage = true
		return ErrCheckFailed
	}
	_, err := fmt.Fprintf(out, "%s mode: nothing wrong\n", r.Mode)
	return err
}

func listenCmd(load Load) *cobra.Command {
	return &cobra.Command{
		Use:   "listen",
		Short: "Print the Stripe CLI command that forwards test events to this deployment",
		Long: `Print the Stripe CLI command that forwards events to this deployment's webhook,
for local development in test mode. It runs nothing and needs no key. The Stripe
CLI must be logged in to the account or sandbox of the key, and prints the signing
secret to configure as stripe_webhook_secrets.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, spec, err := load(cmd.Context())
			if err != nil {
				return err
			}
			if cfg.Billing.Configured() && payforgestripe.KeyMode(cfg.Billing.StripeSecretKey) == payforgestripe.ModeLive {
				return errors.New("the key is a live one: register a webhook endpoint instead of forwarding events")
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "stripe listen --forward-to %s --events %s\n",
				systemauthsvc.BillingWebhookURL(cfg), strings.Join(payforgestripe.WebhookEvents(spec), ","))
			return err
		},
	}
}
