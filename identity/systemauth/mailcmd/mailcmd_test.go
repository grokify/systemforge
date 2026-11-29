package mailcmd

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/mattn/go-sqlite3"

	"github.com/plexusone/systemforge/identity/ent"
	"github.com/plexusone/systemforge/identity/ent/enttest"
	"github.com/plexusone/systemforge/identity/systemauth"
)

func testOpen(t *testing.T) (Open, *ent.Client) {
	t.Helper()
	client := enttest.Open(t, "sqlite3", "file:"+uuid.NewString()+"?mode=memory&cache=shared&_fk=1")
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("closing ent client: %v", err)
		}
	})
	return func(context.Context) (*ent.Client, func() error, error) {
		return client, func() error { return nil }, nil
	}, client
}

func execute(t *testing.T, open Open, args ...string) (string, error) {
	t.Helper()
	cmd := Command(open)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestHaltStatusAndClear(t *testing.T) {
	open, client := testOpen(t)

	out, err := execute(t, open, "halt", "status")
	if err != nil || !strings.Contains(out, "Sign-in mail is sending.") {
		t.Fatalf("status with no halt: %q %v", out, err)
	}
	out, err = execute(t, open, "halt", "clear", "--by", "ops")
	if err != nil || !strings.Contains(out, "not halted") {
		t.Fatalf("clear with no halt: %q %v", out, err)
	}

	store := systemauth.NewEntMailHaltStore(client)
	h, _, err := store.Halt(context.Background(), systemauth.MailHalt{
		Scope: systemauth.MailHaltScopeSignIn, Window: systemauth.MailBudgetWindowDay, Limit: 60, HaltedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	out, err = execute(t, open, "halt", "status")
	if err != nil || !strings.Contains(out, "HALTED") || !strings.Contains(out, h.ID.String()) || !strings.Contains(out, "day budget of 60") {
		t.Fatalf("status while halted: %q %v", out, err)
	}

	if _, err := execute(t, open, "halt", "clear"); err == nil || !strings.Contains(err.Error(), "--by") {
		t.Errorf("clear without --by: %v", err)
	}

	out, err = execute(t, open, "halt", "clear", "--by", "Ada")
	if err != nil || !strings.Contains(out, "Cleared halt "+h.ID.String()) {
		t.Fatalf("clear: %q %v", out, err)
	}
	standing, err := store.Standing(context.Background(), systemauth.MailHaltScopeSignIn)
	if err != nil || standing != nil {
		t.Fatalf("still standing after clear: %+v %v", standing, err)
	}

	out, err = execute(t, open, "halt", "status")
	if err != nil || !strings.Contains(out, "Sign-in mail is sending.") || !strings.Contains(out, "Ada") {
		t.Fatalf("status after clear: %q %v", out, err)
	}
}
