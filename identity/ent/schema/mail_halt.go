package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// MailHalt records that SystemAuth stopped sending a kind of mail because
// its deployment-wide budget ran out (ADR-025). A halt stands until an
// operator clears it; cleared halts are kept as the record of what
// happened. At most one halt per scope stands at a time, so when several
// replicas exhaust the budget together only one records the halt and
// alerts.
type MailHalt struct {
	ent.Schema
}

// Annotations of the MailHalt.
func (MailHalt) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "sf_mail_halts"},
	}
}

// Mixin of the MailHalt.
func (MailHalt) Mixin() []ent.Mixin {
	return []ent.Mixin{
		UUIDMixin{},
	}
}

// Fields of the MailHalt.
func (MailHalt) Fields() []ent.Field {
	return []ent.Field{
		field.String("scope").
			NotEmpty().
			Immutable().
			Comment("The mail that stopped, e.g. sign_in"),
		field.String("window").
			NotEmpty().
			Immutable().
			Comment("The budget window that ran out: hour or day"),
		field.Int("limit").
			NonNegative().
			Immutable().
			Comment("The window's budget when it ran out"),
		field.Time("halted_at").
			Immutable(),
		field.Time("cleared_at").
			Optional().
			Nillable().
			Comment("When an operator lifted the halt; null while it stands"),
		field.String("cleared_by").
			Optional().
			MaxLen(200).
			Comment("Who lifted the halt, as the clearing command was told"),
	}
}

// Indexes of the MailHalt.
func (MailHalt) Indexes() []ent.Index {
	return []ent.Index{
		// One standing halt per scope.
		index.Fields("scope").
			Unique().
			Annotations(entsql.IndexAnnotation{Where: "cleared_at IS NULL"}).
			StorageKey("mail_halt_standing_per_scope"),
		index.Fields("scope", "halted_at"),
	}
}
