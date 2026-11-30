package systemauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/plexusone/omnichat/notify"
	"github.com/plexusone/omnimail/memsender"
)

func budgetMail(perHour, perDay int) *MailConfig {
	return &MailConfig{
		Provider: MailProviderSES, From: "Example <no-reply@example.com>", ProductName: "Example",
		SignInBudget: &SignInBudgetConfig{PerHour: perHour, PerDay: perDay,
			Alert: &MailAlertConfig{Email: []string{"ops@example.com"}}},
	}
}

// webhookRecorder is an http.RoundTripper recording posted bodies.
type webhookRecorder struct {
	mu     sync.Mutex
	bodies []string
}

func (r *webhookRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	b, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.bodies = append(r.bodies, string(b))
	r.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: http.Header{}}, nil
}

type budgetFixture struct {
	s       *Server
	sender  *memsender.Sender
	halts   *MemoryMailHaltStore
	webhook *webhookRecorder
	clock   *time.Time
	handled []MailHalt
}

func newBudgetFixture(t *testing.T, mail *MailConfig) *budgetFixture {
	t.Helper()
	f := &budgetFixture{halts: NewMemoryMailHaltStore(), webhook: &webhookRecorder{}}
	f.s, f.sender = newEmailLoginServer(t, nil, mail, nil,
		WithMailHaltStore(f.halts),
		WithMailHaltHandler(func(_ context.Context, h MailHalt) { f.handled = append(f.handled, h) }))
	now := time.Now()
	f.clock = &now
	b := f.s.mail.budget
	if b == nil {
		t.Fatal("no budget")
	}
	b.now = func() time.Time { return *f.clock }
	w, err := notify.NewWebhook("https://hooks.slack.com/services/T0/B0/x", notify.WithHTTPClient(&http.Client{Transport: f.webhook}))
	if err != nil {
		t.Fatal(err)
	}
	b.alerts.webhook = w
	return f
}

// codesTo counts the sign-in codes mailed to address.
func codesTo(sender *memsender.Sender, address string) int {
	n := 0
	for _, m := range sender.Messages() {
		if len(m.To) == 1 && m.To[0].Email == address && strings.Contains(m.Text, "code") && m.Tags["systemauth"] == string(mailSignInCode) {
			n++
		}
	}
	return n
}

func alertsTo(sender *memsender.Sender, address string) []string {
	var out []string
	for _, m := range sender.Messages() {
		if m.Tags["systemauth"] == "mail_halt_alert" && len(m.To) == 1 && m.To[0].Email == address {
			out = append(out, m.Text)
		}
	}
	return out
}

func discoveryMethods(t *testing.T, s *Server) []string {
	t.Helper()
	w := serve(s, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("discovery: %d", w.Code)
	}
	var doc OpenIDConfiguration
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.SignInMethodsSupported
}

func TestSignInBudgetHaltsAlertsOnceAndHidesEmail(t *testing.T) {
	f := newBudgetFixture(t, budgetMail(2, 0))

	for _, addr := range []string{"a@example.com", "b@example.com"} {
		if w, _ := requestCode(t, f.s, addr); w.Code != http.StatusSeeOther {
			t.Fatalf("request for %s: %d", addr, w.Code)
		}
	}
	w := postIssuerForm(f.s, EmailLoginPath, url.Values{"email": {"c@example.com"}, "return_to": {emailTestReturn}})
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), mailHaltedMessage) {
		t.Fatalf("over budget: %d %s", w.Code, w.Body.String())
	}
	if n := codesTo(f.sender, "c@example.com"); n != 0 {
		t.Errorf("mailed %d codes over budget", n)
	}

	h, err := f.halts.Standing(context.Background(), MailHaltScopeSignIn)
	if err != nil || h == nil || h.Window != MailBudgetWindowHour || h.Limit != 2 {
		t.Fatalf("standing halt = %+v, %v", h, err)
	}
	if len(f.handled) != 1 || f.handled[0].ID != h.ID {
		t.Errorf("handler calls = %+v", f.handled)
	}
	alerts := alertsTo(f.sender, "ops@example.com")
	if len(alerts) != 1 || !strings.Contains(alerts[0], "systemauth mail halt clear") {
		t.Fatalf("alert mail = %q", alerts)
	}
	for _, leak := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		if strings.Contains(alerts[0], leak) {
			t.Errorf("alert names an address: %s", alerts[0])
		}
	}
	if len(f.webhook.bodies) != 1 || !strings.Contains(f.webhook.bodies[0], "sign-in mail halted") {
		t.Fatalf("webhook = %q", f.webhook.bodies)
	}

	// Halted: more requests are refused without alerting again.
	if w := postIssuerForm(f.s, EmailLoginPath, url.Values{"email": {"d@example.com"}, "return_to": {emailTestReturn}}); w.Code != http.StatusServiceUnavailable {
		t.Errorf("while halted: %d", w.Code)
	}
	if got := len(alertsTo(f.sender, "ops@example.com")); got != 1 || len(f.webhook.bodies) != 1 || len(f.handled) != 1 {
		t.Errorf("alerted again: mail %d, webhook %d, handler %d", got, len(f.webhook.bodies), len(f.handled))
	}
	if w := getWithCookies(f.s, EmailLoginPath); w.Code != http.StatusServiceUnavailable {
		t.Errorf("email page while halted: %d", w.Code)
	}
	if w := getWithCookies(f.s, LoginPath+"?return_to="+url.QueryEscape(emailTestReturn)); strings.Contains(w.Body.String(), EmailLoginPath+"?return_to=") {
		t.Errorf("chooser offers email while halted")
	}
	for _, m := range discoveryMethods(t, f.s) {
		if m == emailLoginProvider {
			t.Errorf("discovery offers email while halted")
		}
	}
}

func TestSignInBudgetClearResumesAndResetsTheCount(t *testing.T) {
	f := newBudgetFixture(t, budgetMail(1, 0))
	requestCode(t, f.s, "a@example.com")
	if w := postIssuerForm(f.s, EmailLoginPath, url.Values{"email": {"b@example.com"}, "return_to": {emailTestReturn}}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("over budget: %d", w.Code)
	}

	if _, err := f.halts.Clear(context.Background(), MailHaltScopeSignIn, "ops", *f.clock); err != nil {
		t.Fatal(err)
	}
	// Within the cache's life the instance still sees the halt.
	if w := postIssuerForm(f.s, EmailLoginPath, url.Values{"email": {"b@example.com"}, "return_to": {emailTestReturn}}); w.Code != http.StatusServiceUnavailable {
		t.Errorf("before the cache expired: %d", w.Code)
	}
	*f.clock = f.clock.Add(mailHaltCacheTTL + time.Second)
	if w, _ := requestCode(t, f.s, "b@example.com"); w.Code != http.StatusSeeOther {
		t.Fatalf("after clearing: %d", w.Code)
	}
	if n := codesTo(f.sender, "b@example.com"); n != 1 {
		t.Errorf("codes to b after clearing = %d, want 1", n)
	}
	if got := discoveryMethods(t, f.s); !strings.Contains(strings.Join(got, ","), emailLoginProvider) {
		t.Errorf("discovery after clearing = %v", got)
	}
}

func TestSignInBudgetSuppressedSendsAreNotCounted(t *testing.T) {
	mail := budgetMail(2, 0)
	mail.PerAddress = &RateLimitRule{Requests: 1, Period: Duration(time.Hour)}
	f := newBudgetFixture(t, mail)
	for range 5 {
		requestCode(t, f.s, "same@example.com")
	}
	if n := codesTo(f.sender, "same@example.com"); n != 1 {
		t.Fatalf("codes = %d, want 1", n)
	}
	if h, _ := f.halts.Standing(context.Background(), MailHaltScopeSignIn); h != nil {
		t.Errorf("suppressed sends used up the budget: %+v", h)
	}
}

func TestSignInBudgetDailyWindow(t *testing.T) {
	f := newBudgetFixture(t, budgetMail(0, 1))
	requestCode(t, f.s, "a@example.com")
	postIssuerForm(f.s, EmailLoginPath, url.Values{"email": {"b@example.com"}, "return_to": {emailTestReturn}})
	h, _ := f.halts.Standing(context.Background(), MailHaltScopeSignIn)
	if h == nil || h.Window != MailBudgetWindowDay {
		t.Fatalf("halt = %+v, want the day window", h)
	}
}

// failingHalts is a halt store whose writes fail.
type failingHalts struct{ MemoryMailHaltStore }

func (*failingHalts) Halt(context.Context, MailHalt) (*MailHalt, bool, error) {
	return nil, false, errors.New("database down")
}

func TestSignInBudgetHaltsWhenTheStoreFails(t *testing.T) {
	store := &failingHalts{}
	s, sender := newEmailLoginServer(t, nil, budgetMail(1, 0), nil, WithMailHaltStore(store))
	requestCode(t, s, "a@example.com")
	if w := postIssuerForm(s, EmailLoginPath, url.Values{"email": {"b@example.com"}, "return_to": {emailTestReturn}}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("over budget with a failing store: %d", w.Code)
	}
	if w := postIssuerForm(s, EmailLoginPath, url.Values{"email": {"c@example.com"}, "return_to": {emailTestReturn}}); w.Code != http.StatusServiceUnavailable {
		t.Errorf("instance did not stay halted: %d", w.Code)
	}
	if got := len(alertsTo(sender, "ops@example.com")); got != 1 {
		t.Errorf("alerts = %d, want 1", got)
	}
}

// recoveringHalts fails writes until up is set.
type recoveringHalts struct {
	MemoryMailHaltStore
	up bool
}

func (s *recoveringHalts) Halt(ctx context.Context, h MailHalt) (*MailHalt, bool, error) {
	if !s.up {
		return nil, false, errors.New("database down")
	}
	return s.MemoryMailHaltStore.Halt(ctx, h)
}

// A halt that could not be recorded stays in force past the cache's life,
// alerts once, and is recorded, then clearable, once the store is back.
func TestSignInBudgetUnsavedHaltStaysUntilRecorded(t *testing.T) {
	ctx := context.Background()
	store := &recoveringHalts{}
	s, sender := newEmailLoginServer(t, nil, budgetMail(1, 0), nil, WithMailHaltStore(store))
	now := time.Now()
	s.mail.budget.now = func() time.Time { return now }
	request := func(addr string) int {
		return postIssuerForm(s, EmailLoginPath, url.Values{"email": {addr}, "return_to": {emailTestReturn}}).Code
	}
	if code := request("a@example.com"); code != http.StatusSeeOther {
		t.Fatalf("first request: %d", code)
	}
	for i, addr := range []string{"b@example.com", "c@example.com", "d@example.com"} {
		if code := request(addr); code != http.StatusServiceUnavailable {
			t.Fatalf("request %d with the store down: %d, want 503", i, code)
		}
		now = now.Add(mailHaltCacheTTL + time.Second)
	}

	store.up = true
	if code := request("e@example.com"); code != http.StatusServiceUnavailable {
		t.Fatalf("store back, halt not cleared: %d, want 503", code)
	}
	h, err := store.Standing(ctx, MailHaltScopeSignIn)
	if err != nil || h == nil {
		t.Fatalf("halt not recorded once the store was back: %+v %v", h, err)
	}
	if got := len(alertsTo(sender, "ops@example.com")); got != 1 {
		t.Errorf("alerts = %d, want 1", got)
	}

	if _, err := store.Clear(ctx, MailHaltScopeSignIn, "ops", now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(mailHaltCacheTTL + time.Second)
	if code := request("f@example.com"); code != http.StatusSeeOther {
		t.Errorf("after clearing: %d, want 303", code)
	}
}

// Requests that run out together while the store is down alert once.
func TestSignInBudgetUnsavedHaltAlertsOnceUnderConcurrency(t *testing.T) {
	mail := budgetMail(1, 0)
	mail.SignInBudget.Alert.Email = []string{"oncall@example.com"}
	s, sender := newEmailLoginServer(t, nil, mail, nil, WithMailHaltStore(&failingHalts{}))
	b := s.mail.budget
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.trip(context.Background(), b.windows[0])
		}()
	}
	wg.Wait()
	if got := len(alertsTo(sender, "oncall@example.com")); got != 1 {
		t.Errorf("alerts = %d, want 1", got)
	}
}

func TestSignInBudgetConfigValidation(t *testing.T) {
	alert := &MailAlertConfig{Email: []string{"ops@example.com"}}
	cases := map[string]*SignInBudgetConfig{
		"negative":         {PerHour: -1, Alert: alert},
		"no window":        {Alert: alert},
		"day below hour":   {PerHour: 10, PerDay: 5, Alert: alert},
		"no alert":         {PerHour: 1},
		"empty alert":      {PerHour: 1, Alert: &MailAlertConfig{}},
		"bad email":        {PerHour: 1, Alert: &MailAlertConfig{Email: []string{"not an address"}}},
		"http webhook":     {PerHour: 1, Alert: &MailAlertConfig{WebhookURL: "http://hooks.slack.com/services/x"}},
		"relative webhook": {PerHour: 1, Alert: &MailAlertConfig{WebhookURL: "hooks/x"}},
	}
	for name, c := range cases {
		err := c.validate()
		if !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: err = %v, want ErrInvalidConfig", name, err)
			continue
		}
		if strings.Contains(err.Error(), "hooks.slack.com") {
			t.Errorf("%s: error repeats the webhook URL: %v", name, err)
		}
	}
	ok := []*SignInBudgetConfig{
		nil,
		{PerHour: 20, PerDay: 60, Alert: alert},
		{PerDay: 60, Alert: &MailAlertConfig{WebhookURL: "https://hooks.slack.com/services/T/B/x"}},
	}
	for _, c := range ok {
		if err := c.validate(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestMemoryMailHaltStore(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryMailHaltStore()
	first, created, err := s.Halt(ctx, MailHalt{Scope: MailHaltScopeSignIn, Window: "hour", Limit: 1, HaltedAt: time.Now()})
	if err != nil || !created || !first.Standing() {
		t.Fatalf("first halt: %+v %v %v", first, created, err)
	}
	again, created, err := s.Halt(ctx, MailHalt{Scope: MailHaltScopeSignIn, Window: "day", Limit: 2, HaltedAt: time.Now()})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("second halt: %+v %v %v", again, created, err)
	}
	cleared, err := s.Clear(ctx, MailHaltScopeSignIn, "ops", time.Now())
	if err != nil || cleared == nil || cleared.Standing() || cleared.ClearedBy != "ops" {
		t.Fatalf("clear: %+v %v", cleared, err)
	}
	if none, err := s.Clear(ctx, MailHaltScopeSignIn, "ops", time.Now()); err != nil || none != nil {
		t.Errorf("second clear: %+v %v", none, err)
	}
	if _, created, _ := s.Halt(ctx, MailHalt{Scope: MailHaltScopeSignIn, Window: "hour", Limit: 1, HaltedAt: time.Now()}); !created {
		t.Error("no new halt after clearing")
	}
	list, err := s.List(ctx, MailHaltScopeSignIn, 0)
	if err != nil || len(list) != 2 || list[0].ClearedAt != nil || list[1].ClearedAt == nil {
		t.Errorf("list = %+v %v", list, err)
	}
}
