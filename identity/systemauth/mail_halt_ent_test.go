package systemauth

import (
	"context"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	"github.com/plexusone/systemforge/identity/ent"
	"github.com/plexusone/systemforge/internal/sqlitedb"
)

func TestEntMailHaltStore(t *testing.T) {
	ctx := context.Background()
	s := NewEntMailHaltStore(newEntTestClient(t, "mail_halts"))
	at := time.Now().UTC().Truncate(time.Second)

	if h, err := s.Standing(ctx, MailHaltScopeSignIn); err != nil || h != nil {
		t.Fatalf("standing before any halt: %+v %v", h, err)
	}
	first, created, err := s.Halt(ctx, MailHalt{Scope: MailHaltScopeSignIn, Window: MailBudgetWindowHour, Limit: 20, HaltedAt: at})
	if err != nil || !created || first.Window != MailBudgetWindowHour || first.Limit != 20 {
		t.Fatalf("first halt: %+v %v %v", first, created, err)
	}
	again, created, err := s.Halt(ctx, MailHalt{Scope: MailHaltScopeSignIn, Window: MailBudgetWindowDay, Limit: 60, HaltedAt: at})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("second halt while one stands: %+v %v %v", again, created, err)
	}
	standing, err := s.Standing(ctx, MailHaltScopeSignIn)
	if err != nil || standing == nil || standing.ID != first.ID {
		t.Fatalf("standing: %+v %v", standing, err)
	}

	cleared, err := s.Clear(ctx, MailHaltScopeSignIn, "ops", at.Add(time.Hour))
	if err != nil || cleared == nil || cleared.Standing() || cleared.ClearedBy != "ops" {
		t.Fatalf("clear: %+v %v", cleared, err)
	}
	if none, err := s.Clear(ctx, MailHaltScopeSignIn, "ops", at); err != nil || none != nil {
		t.Errorf("clear with none standing: %+v %v", none, err)
	}
	if h, err := s.Standing(ctx, MailHaltScopeSignIn); err != nil || h != nil {
		t.Errorf("standing after clearing: %+v %v", h, err)
	}

	next, created, err := s.Halt(ctx, MailHalt{Scope: MailHaltScopeSignIn, Window: MailBudgetWindowDay, Limit: 60, HaltedAt: at.Add(2 * time.Hour)})
	if err != nil || !created || next.ID == first.ID {
		t.Fatalf("halt after clearing: %+v %v %v", next, created, err)
	}
	list, err := s.List(ctx, MailHaltScopeSignIn, 0)
	if err != nil || len(list) != 2 || list[0].ID != next.ID || list[1].ClearedAt == nil {
		t.Errorf("list: %+v %v", list, err)
	}
	if one, err := s.List(ctx, MailHaltScopeSignIn, 1); err != nil || len(one) != 1 {
		t.Errorf("list limit 1: %+v %v", one, err)
	}
}

// singleConnClient is an Ent client on one SQLite connection: in-memory
// SQLite answers concurrent writers with "table is locked" where PostgreSQL
// would make them wait, so the writers queue, and each still has to win or
// lose the unique index.
func singleConnClient(t *testing.T, name string) *ent.Client {
	t.Helper()
	db, err := sqlitedb.Open("file:" + name + "?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.SQLite, db)))
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("closing ent client: %v", err)
		}
	})
	if err := client.Schema.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	return client
}

func TestEntMailHaltStoreOneStandingHaltUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	s := NewEntMailHaltStore(singleConnClient(t, "mail_halts_concurrent"))
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, c, err := s.Halt(ctx, MailHalt{Scope: MailHaltScopeSignIn, Window: MailBudgetWindowHour, Limit: 1, HaltedAt: time.Now()})
			if err != nil {
				t.Error(err)
				return
			}
			if c {
				mu.Lock()
				created++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if created != 1 {
		t.Errorf("%d halts recorded, want 1", created)
	}
}
