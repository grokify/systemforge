package systemauth

import (
	"context"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/plexusone/systemforge/identity/ent"
	"github.com/plexusone/systemforge/identity/ent/mailhalt"
)

// EntMailHaltStore is a MailHaltStore backed by the sf_mail_halts table. A
// partial unique index allows one standing halt per scope, so when several
// instances run out of budget together exactly one records the halt.
type EntMailHaltStore struct {
	db *ent.Client
}

// NewEntMailHaltStore creates a mail halt store on client.
func NewEntMailHaltStore(client *ent.Client) *EntMailHaltStore {
	return &EntMailHaltStore{db: client}
}

// Halt implements MailHaltStore.
func (s *EntMailHaltStore) Halt(ctx context.Context, h MailHalt) (*MailHalt, bool, error) {
	create := s.db.MailHalt.Create().
		SetScope(h.Scope).
		SetWindow(h.Window).
		SetLimit(h.Limit).
		SetHaltedAt(h.HaltedAt)
	if h.ID != uuid.Nil {
		create.SetID(h.ID)
	}
	row, err := create.Save(ctx)
	if err == nil {
		return toMailHalt(row), true, nil
	}
	if !ent.IsConstraintError(err) {
		return nil, false, fmt.Errorf("recording mail halt: %w", err)
	}
	// Another instance recorded the halt first.
	standing, serr := s.Standing(ctx, h.Scope)
	if serr != nil {
		return nil, false, serr
	}
	if standing == nil {
		return nil, false, fmt.Errorf("recording mail halt: %w", err)
	}
	return standing, false, nil
}

// Standing implements MailHaltStore.
func (s *EntMailHaltStore) Standing(ctx context.Context, scope string) (*MailHalt, error) {
	row, err := s.db.MailHalt.Query().
		Where(mailhalt.Scope(scope), mailhalt.ClearedAtIsNil()).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading mail halt: %w", err)
	}
	return toMailHalt(row), nil
}

// Clear implements MailHaltStore. The update applies only while the halt
// still stands, so two operators clearing at once record one clear.
func (s *EntMailHaltStore) Clear(ctx context.Context, scope, by string, at time.Time) (*MailHalt, error) {
	standing, err := s.Standing(ctx, scope)
	if err != nil || standing == nil {
		return nil, err
	}
	n, err := s.db.MailHalt.Update().
		Where(mailhalt.ID(standing.ID), mailhalt.ClearedAtIsNil()).
		SetClearedAt(at).
		SetClearedBy(by).
		Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("clearing mail halt: %w", err)
	}
	if n == 0 {
		return nil, nil
	}
	cleared := at
	standing.ClearedAt, standing.ClearedBy = &cleared, by
	return standing, nil
}

// List implements MailHaltStore.
func (s *EntMailHaltStore) List(ctx context.Context, scope string, limit int) ([]MailHalt, error) {
	q := s.db.MailHalt.Query().
		Where(mailhalt.Scope(scope)).
		Order(mailhalt.ByHaltedAt(sql.OrderDesc()))
	if limit > 0 {
		q = q.Limit(limit)
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing mail halts: %w", err)
	}
	out := make([]MailHalt, 0, len(rows))
	for _, row := range rows {
		out = append(out, *toMailHalt(row))
	}
	return out, nil
}

func toMailHalt(row *ent.MailHalt) *MailHalt {
	return &MailHalt{
		ID:        row.ID,
		Scope:     row.Scope,
		Window:    row.Window,
		Limit:     row.Limit,
		HaltedAt:  row.HaltedAt,
		ClearedAt: row.ClearedAt,
		ClearedBy: row.ClearedBy,
	}
}
