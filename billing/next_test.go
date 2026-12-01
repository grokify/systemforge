package billing

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/plexusone/payforge"
	"github.com/plexusone/payforge/payforgetest"
	"github.com/plexusone/systemspec-pricingpackaging/pricingspec"

	"github.com/plexusone/systemforge/identity/ent"
	"github.com/plexusone/systemforge/identity/ent/subscription"
)

// orgSink gives the conformance suite's account the ID of an organization.
type orgSink struct {
	payforge.EntitlementSink
	org uuid.UUID
}

func (s orgSink) Apply(ctx context.Context, e payforge.Entitlement) error {
	e.Subject = s.org.String()
	return s.EntitlementSink.Apply(ctx, e)
}

func platformRow(t *testing.T, db *ent.Client, org uuid.UUID) *ent.Subscription {
	t.Helper()
	row, err := db.Subscription.Query().Where(subscription.OrganizationIDEQ(org), subscription.ListingIDIsNil()).Only(context.Background())
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestSinkKeepsNext(t *testing.T) {
	payforgetest.Next(t, func(t *testing.T) (payforge.EntitlementSink, func(string) (payforge.Next, bool)) {
		r := newCheckoutRig(t)
		return orgSink{r.sink, r.buyer}, func(string) (payforge.Next, bool) {
			row := platformRow(t, r.db, r.buyer)
			if row == nil {
				return payforge.Next{}, false
			}
			n := payforge.Next{Kind: payforge.NextKind(row.NextKind), Plan: row.NextPlan, Interval: pricingspec.Interval(row.NextInterval)}
			if row.NextAt != nil {
				n.At = *row.NextAt
			}
			return n, true
		}
	})
}

// The console that does not know next still says what it can: that a subscription
// is canceled, and no more once that is undone.
func TestSinkKeepsCancelAtPeriodEnd(t *testing.T) {
	at := time.Now().Add(24 * time.Hour)
	for _, tc := range []struct {
		name    string
		next    payforge.Next
		unknown bool
		want    bool
	}{
		{"ends", payforge.Next{Kind: payforge.NextEnds, At: at, Plan: "free"}, false, true},
		{"ends, with no date", payforge.Next{Kind: payforge.NextEnds}, false, true},
		{"changes", payforge.Next{Kind: payforge.NextChanges, At: at, Plan: "pro"}, false, false},
		{"nothing", payforge.Next{}, false, false},
	} {
		for _, first := range []bool{true, false} { // a new row, and one that says the opposite
			r := newCheckoutRig(t)
			e := payforge.Entitlement{Subject: r.buyer.String(), Plan: "pro", Status: "active", SubscriptionID: "sub_1", CustomerID: "cus_1", ValidUntil: at, Interval: pricingspec.IntervalYear}
			if !first {
				before := e
				if !tc.want {
					before.Next = payforge.Next{Kind: payforge.NextEnds, At: at}
				}
				if err := r.sink.Apply(context.Background(), before); err != nil {
					t.Fatal(err)
				}
			}
			e.Next, e.NextUnknown = tc.next, tc.unknown
			if err := r.sink.Apply(context.Background(), e); err != nil {
				t.Fatal(err)
			}
			row := platformRow(t, r.db, r.buyer)
			if row.CancelAtPeriodEnd != tc.want || row.BillingInterval != "year" || row.PlanTier != "pro" {
				t.Errorf("%s, first %v: %+v", tc.name, first, row)
			}
		}
	}
}

// An unread schedule keeps what is stored, is logged, and still applies the plan.
func TestSinkLogsAnUnknownSchedule(t *testing.T) {
	r := newCheckoutRig(t)
	var log strings.Builder
	sink := NewSink(r.db, WithSinkLogger(slog.New(slog.NewTextHandler(&log, nil))))
	e := payforge.Entitlement{Subject: r.buyer.String(), Plan: "pro", Status: "active", SubscriptionID: "sub_1", CustomerID: "cus_1", NextUnknown: true}
	if err := sink.Apply(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if row := platformRow(t, r.db, r.buyer); row == nil || row.PlanTier != "pro" {
		t.Errorf("row = %+v", row)
	}
	if !strings.Contains(log.String(), "subscription schedules") || strings.Contains(log.String(), "cus_1") {
		t.Errorf("log = %s", log.String())
	}
}

func TestConsoleShowsWhatIsNext(t *testing.T) {
	r := newConsoleRig(t, true)
	at := time.Date(2027, 1, 1, 5, 42, 0, 0, time.UTC)
	apply := func(n payforge.Next) map[string]any {
		t.Helper()
		if err := r.sink.Apply(context.Background(), payforge.Entitlement{
			Subject: r.buyer.String(), Plan: "pro", Granted: true, Status: "active", SubscriptionID: "sub_1", CustomerID: "cus_1",
			ValidUntil: at.Add(-time.Hour), Interval: pricingspec.IntervalMonth, Next: n,
		}); err != nil {
			t.Fatal(err)
		}
		code, out := r.do(t, http.MethodGet, r.buyer, "", "")
		sub, _ := out["subscription"].(map[string]any)
		if code != http.StatusOK || out["plan"] != "pro" || sub["interval"] != "month" {
			t.Fatalf("status: %d %v", code, out)
		}
		return sub
	}
	when := func(v any) time.Time {
		s, _ := v.(string)
		got, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatalf("at = %v: %v", v, err)
		}
		return got
	}

	sub := apply(payforge.Next{Kind: payforge.NextEnds, At: at, Plan: "free"})
	next, _ := sub["next"].(map[string]any)
	if next["kind"] != "ends" || next["plan"] != "free" || !when(next["at"]).Equal(at) || sub["cancelAtPeriodEnd"] != true {
		t.Errorf("canceled: %v", sub)
	}
	sub = apply(payforge.Next{Kind: payforge.NextChanges, At: at, Plan: "pro", Interval: pricingspec.IntervalYear})
	next, _ = sub["next"].(map[string]any)
	if next["kind"] != "changes" || next["plan"] != "pro" || next["interval"] != "year" || sub["cancelAtPeriodEnd"] != false {
		t.Errorf("changing: %v", sub)
	}
	sub = apply(payforge.Next{Kind: payforge.NextChanges})
	next, _ = sub["next"].(map[string]any)
	if _, has := next["at"]; next["kind"] != "changes" || has || next["plan"] != nil {
		t.Errorf("changing to something unknown: %v", sub)
	}
	if sub = apply(payforge.Next{}); sub["next"] != nil {
		t.Errorf("renewing: %v", sub)
	}
}

func TestConsoleShowsTaxAndTheApp(t *testing.T) {
	for _, paid := range []bool{true, false} {
		r := newConsoleRig(t, paid)
		c, ok := r.h.(*Console)
		if !ok {
			t.Fatalf("handler is %T", r.h)
		}
		if _, out := r.do(t, http.MethodGet, r.buyer, "", ""); out["app"] != nil || out["taxAdded"] != nil {
			t.Errorf("without either: %v", out)
		}
		c.cfg.TaxAdded, c.cfg.App = true, &App{Name: "Boards", URL: "https://app.example.com/"}
		_, out := r.do(t, http.MethodGet, r.buyer, "", "")
		app, _ := out["app"].(map[string]any)
		if app["name"] != "Boards" || app["url"] != "https://app.example.com/" || (out["taxAdded"] == true) != paid {
			t.Errorf("paid %v: %v", paid, out)
		}
	}
}
