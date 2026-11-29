// Package mailcmd provides the operator commands for SystemAuth's mail as a
// cobra command a host CLI mounts: "mail halt status" and "mail halt
// clear" (ADR-025). They open the identity database directly, so they work
// whether or not the server is running, and never change the schema; the
// tables come from the schema migration.
package mailcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/plexusone/systemforge/identity/ent"
	"github.com/plexusone/systemforge/identity/systemauth"
)

// Open opens the identity database for one command, returning its client
// and the function that closes it.
type Open func(ctx context.Context) (client *ent.Client, closeFn func() error, err error)

// historyShown is how many past halts status lists.
const historyShown = 5

// run opens the database, runs fn on its halt store and closes it,
// reporting a close failure when fn succeeded.
func run(ctx context.Context, open Open, fn func(context.Context, systemauth.MailHaltStore) error) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	client, closeFn, err := open(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := closeFn(); cerr != nil && err == nil {
			err = fmt.Errorf("closing database: %w", cerr)
		}
	}()
	return fn(ctx, systemauth.NewEntMailHaltStore(client))
}

// Command returns "mail": SystemAuth's mail, with "halt status" and "halt
// clear".
func Command(open Open) *cobra.Command {
	mail := &cobra.Command{
		Use:   "mail",
		Short: "Inspect and clear halts of SystemAuth's sign-in mail",
	}
	halt := &cobra.Command{
		Use:   "halt",
		Short: "Show or clear the halt of sign-in mail",
		Long: `When mail.sign_in_budget is used up, SystemAuth stops sending sign-in mail
(email sign-in codes and email verification links) and alerts. Sign-in mail
stays halted until an operator clears it here, after reviewing the security
event log. Clearing resets the budget; running instances resume within 30
seconds.`,
	}
	halt.AddCommand(statusCommand(open), clearCommand(open))
	mail.AddCommand(halt)
	return mail
}

func statusCommand(open Open) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether sign-in mail is halted, and recent halts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.Context(), open, func(ctx context.Context, store systemauth.MailHaltStore) error {
				halts, err := store.List(ctx, systemauth.MailHaltScopeSignIn, historyShown)
				if err != nil {
					return err
				}
				return writeStatus(cmd.OutOrStdout(), halts)
			})
		},
	}
}

func clearCommand(open Open) *cobra.Command {
	var by string
	cmd := &cobra.Command{
		Use:   "clear",
		Short: "Clear the halt of sign-in mail, so it resumes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			by = strings.TrimSpace(by)
			if by == "" {
				return errors.New("--by is required: say who is clearing the halt")
			}
			return run(cmd.Context(), open, func(ctx context.Context, store systemauth.MailHaltStore) error {
				cleared, err := store.Clear(ctx, systemauth.MailHaltScopeSignIn, by, time.Now().UTC())
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if cleared == nil {
					_, err = fmt.Fprintln(out, "Sign-in mail is not halted; nothing to clear.")
					return err
				}
				_, err = fmt.Fprintf(out, "Cleared halt %s (the %s budget of %d ran out at %s).\nRunning instances resume sending sign-in mail within 30 seconds.\n",
					cleared.ID, cleared.Window, cleared.Limit, cleared.HaltedAt.UTC().Format(time.RFC3339))
				return err
			})
		},
	}
	cmd.Flags().StringVar(&by, "by", "", "who is clearing the halt, recorded with it (required)")
	return cmd
}

// writeStatus prints whether sign-in mail is halted, then recent halts.
func writeStatus(out io.Writer, halts []systemauth.MailHalt) error {
	standing := len(halts) > 0 && halts[0].Standing()
	var err error
	if standing {
		h := halts[0]
		_, err = fmt.Fprintf(out, "Sign-in mail is HALTED since %s: the %s budget of %d ran out (halt %s).\nClear it with: mail halt clear --by <your name>\n",
			h.HaltedAt.UTC().Format(time.RFC3339), h.Window, h.Limit, h.ID)
	} else {
		_, err = fmt.Fprintln(out, "Sign-in mail is sending.")
	}
	if err != nil || len(halts) == 0 {
		return err
	}
	if _, err := fmt.Fprintln(out, "\nRecent halts:"); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "HALTED\tWINDOW\tLIMIT\tCLEARED\tBY"); err != nil {
		return err
	}
	for _, h := range halts {
		cleared, by := "-", "-"
		if h.ClearedAt != nil {
			cleared, by = h.ClearedAt.UTC().Format(time.RFC3339), h.ClearedBy
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", h.HaltedAt.UTC().Format(time.RFC3339), h.Window, h.Limit, cleared, by); err != nil {
			return err
		}
	}
	return tw.Flush()
}
