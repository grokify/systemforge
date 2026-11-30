package analytics

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"
)

var testKey = bytes.Repeat([]byte{7}, MinIDKeyLen)

func TestIDsAreKeyedAndNamespaced(t *testing.T) {
	other := bytes.Repeat([]byte{8}, MinIDKeyLen)
	if DistinctID(testKey, "x") == DistinctID(other, "x") {
		t.Error("the distinct ID does not depend on the key")
	}
	if DistinctID(testKey, "x") == OrganizationRef(testKey, "x") {
		t.Error("a principal and an organization with the same ID match")
	}
	// A change here makes every person new in analytics: the value is fixed.
	if got, want := DistinctID(testKey, "x"), "f4aaafa4595e3bd090d989073004b8cb0fe257640c3952fef1de1987f9568f64"; got != want {
		t.Errorf("DistinctID = %s, want %s", got, want)
	}
}

func TestValidate(t *testing.T) {
	if err := StandardEvents().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]Events{
		"personal prop":     {"signed_up": {"email"}},
		"personal part":     {"signed_up": {"billing_address"}},
		"reserved prop":     {"signed_up": {"org_id"}},
		"bad event name":    {"Signed Up": {}},
		"bad property name": {"signed_up": {"Plan"}},
		"empty":             {},
		"nil":               nil,
	} {
		if err := r.Validate(); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: err = %v, want ErrConfig", name, err)
		}
	}
}

func TestMergeEvents(t *testing.T) {
	own := Events{"report_created": {"format"}}
	got, err := MergeEvents(StandardEvents(), own)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(StandardEvents())+1 {
		t.Errorf("merged %d events", len(got))
	}
	got["report_created"][0] = "changed"
	if own["report_created"][0] != "format" {
		t.Error("the merge shares its argument's memory")
	}
	if _, err := MergeEvents(StandardEvents(), Events{EventActivated: {"more"}}); !errors.Is(err, ErrConfig) {
		t.Errorf("a duplicate: err = %v, want ErrConfig", err)
	}
}

func TestCheckRefusesInvalidEvents(t *testing.T) {
	for want, e := range map[string]Event{
		"not a registered event":       {Name: "page_scrolled", Site: "build", PrincipalID: "p1"},
		"site is missing or malformed": {Name: EventActivated, PrincipalID: "p1"},
		"no principal":                 {Name: EventActivated, Site: "build"},
	} {
		if _, _, err := StandardEvents().Check(e, 200); err == nil || err.Error() != want {
			t.Errorf("err = %v, want %s", err, want)
		}
	}
}

func TestCheckRemovesBadProperties(t *testing.T) {
	check := func(k string, v any) (kept bool, reason string) {
		t.Helper()
		props, removed, err := StandardEvents().Check(Event{Name: EventFeatureUsed, Site: "build", PrincipalID: "p1",
			Props: map[string]any{k: v}}, 10)
		if err != nil {
			t.Fatal(err)
		}
		_, kept = props[k]
		return kept, removed[k]
	}
	for _, v := range []any{"roadmap", true, 3, int64(3), 1.5, float32(1.5)} {
		if kept, reason := check("feature", v); !kept || reason != "" {
			t.Errorf("%v (%T) was removed: %s", v, v, reason)
		}
	}
	for _, tt := range []struct {
		k    string
		v    any
		want string
	}{
		{"email", "ann@example.com", "not registered for this event"},
		{"site", "spoofed", "not registered for this event"},
		{"feature", "a long feature name", "value too long"},
		{"feature", []string{"nested"}, "value is not a string, boolean or number"},
		{"feature", nil, "value is not a string, boolean or number"},
		{"feature", math.NaN(), "value is not a finite number"},
		{"feature", math.Inf(1), "value is not a finite number"},
		{"feature", float32(math.Inf(-1)), "value is not a finite number"},
	} {
		if kept, reason := check(tt.k, tt.v); kept || reason != tt.want {
			t.Errorf("%s=%v: kept %v, reason %q, want %q", tt.k, tt.v, kept, reason, tt.want)
		}
	}
}

func TestNop(t *testing.T) {
	c := Nop()
	c.Capture(context.Background(), Event{})
	if err := c.Close(context.Background()); err != nil {
		t.Error(err)
	}
}
