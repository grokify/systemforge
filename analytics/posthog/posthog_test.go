package posthog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/plexusone/systemforge/analytics"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader("{}"))}
}

func TestSend(t *testing.T) {
	var got batch
	s := Sender{Token: "phc_test", Host: "https://posthog.test/", HTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.String() != "https://posthog.test/batch/" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request = %s %s %v", r.Method, r.URL, r.Header)
		}
		return answer(http.StatusOK), json.NewDecoder(r.Body).Decode(&got)
	})}}
	props := map[string]any{"plan": "free"}
	err := s.Send(context.Background(), []analytics.Message{{
		ID: "id-1", Event: "e", DistinctID: "d", Properties: props, Time: time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got.APIKey != "phc_test" || len(got.Batch) != 1 {
		t.Fatalf("batch = %+v", got)
	}
	m := got.Batch[0]
	if m.UUID != "id-1" || m.Event != "e" || m.DistinctID != "d" || m.Timestamp != "2026-11-04T09:00:00Z" {
		t.Errorf("message = %+v", m)
	}
	p := m.Properties
	if p["plan"] != "free" || p["$lib"] != DefaultLib || p["$geoip_disable"] != true || p["$process_person_profile"] != false || len(p) != 4 {
		t.Errorf("properties = %v", p)
	}
	if len(props) != 1 {
		t.Error("Send changed the message's properties")
	}
}

func TestSendFails(t *testing.T) {
	for name, rt := range map[string]roundTrip{
		"status":  func(*http.Request) (*http.Response, error) { return answer(http.StatusServiceUnavailable), nil },
		"network": func(*http.Request) (*http.Response, error) { return nil, errors.New("unreachable") },
	} {
		s := Sender{Token: "phc_test", HTTPClient: &http.Client{Transport: rt}}
		err := s.Send(context.Background(), []analytics.Message{{Event: "e"}})
		if err == nil || strings.Contains(err.Error(), "phc_test") {
			t.Errorf("%s: err = %v, want an error without the token", name, err)
		}
	}
}

func TestFromEnv(t *testing.T) {
	t.Setenv(EnvSwitch, "")
	t.Setenv(EnvToken, "phc_test")
	t.Setenv(EnvHost, "https://example.test")
	t.Setenv(EnvIDKey, strings.Repeat("ab", analytics.MinIDKeyLen))
	s, key, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if s != (Sender{Token: "phc_test", Host: "https://example.test"}) || len(key) != analytics.MinIDKeyLen {
		t.Error("the sender and key do not match the environment")
	}

	t.Setenv(EnvIDKey, "zz")
	if _, _, err := FromEnv(); !errors.Is(err, analytics.ErrConfig) || strings.Contains(err.Error(), "'z'") {
		t.Errorf("a bad key: err = %v, want ErrConfig without the key", err)
	}

	t.Setenv(EnvSwitch, "OFF")
	if s, _, err := FromEnv(); s != nil || err != nil {
		t.Errorf("TELEMETRY=OFF: sender = %v, err = %v", s, err)
	}
	t.Setenv(EnvSwitch, "")
	t.Setenv(EnvToken, "")
	if s, _, err := FromEnv(); s != nil || err != nil {
		t.Errorf("no token: sender = %v, err = %v", s, err)
	}
}
