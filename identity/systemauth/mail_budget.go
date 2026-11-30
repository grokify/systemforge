package systemauth

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/plexusone/omnichat/notify"
	"github.com/plexusone/omnimail"

	"github.com/plexusone/systemforge/contract/audit"
	"github.com/plexusone/systemforge/session/ratelimit"
)

// The deployment-wide budget for sign-in mail (ADR-025). Sign-in mail is
// what a person who is not signed in can make SystemAuth send: email
// sign-in codes, and the links that verify a provider email during a
// social sign-in. When the budget runs out, sign-in mail halts until an
// operator clears the halt, and the operator is alerted once.

const (
	// MailHaltScopeSignIn is the scope of a halt of sign-in mail.
	MailHaltScopeSignIn = "sign_in"

	// MailBudgetWindowHour and MailBudgetWindowDay name the budget's
	// windows in a halt.
	MailBudgetWindowHour = "hour"
	MailBudgetWindowDay  = "day"

	// EventMailHalted records that sign-in mail halted: its budget ran out.
	EventMailHalted = "systemauth.mail.halted"
	// EventMailResumed records that a halt was cleared and sign-in mail
	// resumed, as seen by this instance.
	EventMailResumed = "systemauth.mail.resumed"

	// mailHaltCacheTTL is how long an instance trusts its last reading of
	// the halt, so a halt or a clear on another instance or from the
	// command line takes effect within it.
	mailHaltCacheTTL = 30 * time.Second
	// mailAlertTimeout bounds delivering one halt's alerts.
	mailAlertTimeout = 15 * time.Second
	// signInBudgetPolicy names the budget's counters in the rate storage.
	signInBudgetPolicy = "mail_sign_in_budget"
)

// SignInBudgetConfig bounds the sign-in mail the deployment sends, across
// all addresses and clients (ADR-025).
type SignInBudgetConfig struct {
	// PerHour is how many sign-in messages may be sent in an hour.
	PerHour int `json:"per_hour,omitempty" yaml:"per_hour,omitempty" jsonschema:"minimum=0,description=Sign-in messages allowed per hour (0: no hourly bound)"`
	// PerDay is how many sign-in messages may be sent in a day.
	PerDay int `json:"per_day,omitempty" yaml:"per_day,omitempty" jsonschema:"minimum=0,description=Sign-in messages allowed per day (0: no daily bound)"`
	// Alert says who hears of a halt. It is required: a halt nobody hears
	// about only looks like an outage.
	Alert *MailAlertConfig `json:"alert" yaml:"alert" jsonschema:"required,description=Where a halt is reported"`
}

// MailAlertConfig is where SystemAuth reports a halt of sign-in mail.
type MailAlertConfig struct {
	// Email lists addresses mailed when sign-in mail halts. The alert is
	// sent outside the budget, once per halt.
	Email []string `json:"email,omitempty" yaml:"email,omitempty" jsonschema:"description=Addresses mailed when sign-in mail halts"`
	// WebhookURL is a Slack or Discord incoming webhook (or another URL,
	// which receives JSON) posted to when sign-in mail halts. It is a
	// secret: keep it in the environment, ${SYSTEMAUTH_ALERT_WEBHOOK_URL}.
	WebhookURL string `json:"webhook_url,omitempty" yaml:"webhook_url,omitempty" jsonschema:"description=Incoming webhook posted to when sign-in mail halts (use env var expansion)"`
}

func (c *SignInBudgetConfig) validate() error {
	if c == nil {
		return nil
	}
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: mail.sign_in_budget: %s", ErrInvalidConfig, fmt.Sprintf(format, args...))
	}
	if c.PerHour < 0 || c.PerDay < 0 {
		return invalid("per_hour and per_day must not be negative")
	}
	if c.PerHour == 0 && c.PerDay == 0 {
		return invalid("set per_hour, per_day or both")
	}
	if c.PerHour > 0 && c.PerDay > 0 && c.PerDay < c.PerHour {
		return invalid("per_day (%d) must be at least per_hour (%d)", c.PerDay, c.PerHour)
	}
	if c.Alert == nil || (len(c.Alert.Email) == 0 && strings.TrimSpace(c.Alert.WebhookURL) == "") {
		return invalid("alert needs email, webhook_url or both, so a halt is heard about")
	}
	for _, addr := range c.Alert.Email {
		if _, err := omnimail.ParseAddress(addr); err != nil {
			return invalid("alert.email: %v", err)
		}
	}
	if c.Alert.WebhookURL != "" {
		if _, err := notify.NewWebhook(c.Alert.WebhookURL); err != nil {
			// The error never repeats the URL, which is a secret.
			return invalid("alert.webhook_url: %v", err)
		}
	}
	return nil
}

// MailHalt is a stop of a kind of mail whose budget ran out. It stands
// until cleared.
type MailHalt struct {
	ID uuid.UUID
	// Scope is the mail that stopped (MailHaltScopeSignIn).
	Scope string
	// Window is the budget window that ran out: hour or day.
	Window string
	// Limit is that window's budget.
	Limit int
	// HaltedAt is when the halt was recorded.
	HaltedAt time.Time
	// ClearedAt is when an operator cleared it; nil while it stands.
	ClearedAt *time.Time
	// ClearedBy is who cleared it, as the clearing command was told.
	ClearedBy string
}

// Standing reports whether the halt is still in force.
func (h *MailHalt) Standing() bool { return h != nil && h.ClearedAt == nil }

// MailHaltStore keeps halts of mail. At most one halt per scope stands.
type MailHaltStore interface {
	// Halt records h unless a halt of its scope already stands. It returns
	// the standing halt and whether this call recorded it.
	Halt(ctx context.Context, h MailHalt) (*MailHalt, bool, error)
	// Standing returns the scope's standing halt, or nil.
	Standing(ctx context.Context, scope string) (*MailHalt, error)
	// Clear lifts the scope's standing halt, recording who and when, and
	// returns it; nil when none stands.
	Clear(ctx context.Context, scope, by string, at time.Time) (*MailHalt, error)
	// List returns the scope's halts, newest first, at most limit.
	List(ctx context.Context, scope string, limit int) ([]MailHalt, error)
}

// MailHaltHandler is told of each halt this instance records, after it is
// recorded, for an application that alerts another way.
type MailHaltHandler func(ctx context.Context, h MailHalt)

// WithMailHaltStore sets the store of mail halts. Defaults to an
// EntMailHaltStore when the server uses EntStorage, otherwise memory (one
// instance; a restart forgets a halt).
func WithMailHaltStore(store MailHaltStore) Option {
	return func(s *Server) { s.mailHalts = store }
}

// WithMailHaltHandler sets a function told of each halt of sign-in mail,
// besides the configured alerts.
func WithMailHaltHandler(h MailHaltHandler) Option {
	return func(s *Server) { s.mailHaltHandler = h }
}

// MemoryMailHaltStore keeps halts in memory, for tests and single-instance
// development servers.
type MemoryMailHaltStore struct {
	mu    sync.Mutex
	halts []MailHalt
}

// NewMemoryMailHaltStore creates an empty store.
func NewMemoryMailHaltStore() *MemoryMailHaltStore { return &MemoryMailHaltStore{} }

// Halt implements MailHaltStore.
func (s *MemoryMailHaltStore) Halt(_ context.Context, h MailHalt) (*MailHalt, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.halts {
		if s.halts[i].Scope == h.Scope && s.halts[i].ClearedAt == nil {
			out := s.halts[i]
			return &out, false, nil
		}
	}
	if h.ID == uuid.Nil {
		h.ID = uuid.New()
	}
	h.ClearedAt, h.ClearedBy = nil, ""
	s.halts = append(s.halts, h)
	return &h, true, nil
}

// Standing implements MailHaltStore.
func (s *MemoryMailHaltStore) Standing(_ context.Context, scope string) (*MailHalt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.halts {
		if s.halts[i].Scope == scope && s.halts[i].ClearedAt == nil {
			out := s.halts[i]
			return &out, nil
		}
	}
	return nil, nil
}

// Clear implements MailHaltStore.
func (s *MemoryMailHaltStore) Clear(_ context.Context, scope, by string, at time.Time) (*MailHalt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.halts {
		if s.halts[i].Scope == scope && s.halts[i].ClearedAt == nil {
			t := at
			s.halts[i].ClearedAt, s.halts[i].ClearedBy = &t, by
			out := s.halts[i]
			return &out, nil
		}
	}
	return nil, nil
}

// List implements MailHaltStore.
func (s *MemoryMailHaltStore) List(_ context.Context, scope string, limit int) ([]MailHalt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []MailHalt
	for i := len(s.halts) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if s.halts[i].Scope == scope {
			out = append(out, s.halts[i])
		}
	}
	return out, nil
}

// budgetWindow is one window of the budget.
type budgetWindow struct {
	name  string
	limit ratelimit.Limit
}

// signInBudget counts sign-in mail against the budget and keeps the halt.
type signInBudget struct {
	windows []budgetWindow
	rates   ratelimit.Storage
	halts   MailHaltStore
	alerts  mailAlerts
	onHalt  MailHaltHandler
	emit    func(context.Context, *audit.Event)
	now     func() time.Time

	mu       sync.Mutex
	cached   *MailHalt // the standing halt last read, or nil
	cachedAt time.Time
	read     bool // whether the halt has been read at all
	// unsaved is a halt this instance could not record. It stays in force
	// here, and recording it is retried, until the store takes it.
	unsaved *MailHalt
}

// newSignInBudget builds the budget for cfg, or nil without one.
func newSignInBudget(s *Server, m *mailer, cfg *SignInBudgetConfig) (*signInBudget, error) {
	if cfg == nil {
		return nil, nil
	}
	b := &signInBudget{
		rates:  s.rates,
		halts:  s.mailHalts,
		onHalt: s.mailHaltHandler,
		emit:   s.emitEvent,
		now:    time.Now,
		alerts: mailAlerts{mailer: m, logger: s.logger},
	}
	if cfg.PerHour > 0 {
		b.windows = append(b.windows, budgetWindow{MailBudgetWindowHour, ratelimit.Limit{Rate: cfg.PerHour, Period: time.Hour, Burst: cfg.PerHour}})
	}
	if cfg.PerDay > 0 {
		b.windows = append(b.windows, budgetWindow{MailBudgetWindowDay, ratelimit.Limit{Rate: cfg.PerDay, Period: 24 * time.Hour, Burst: cfg.PerDay}})
	}
	for _, addr := range cfg.Alert.Email {
		a, err := omnimail.ParseAddress(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: mail.sign_in_budget.alert.email: %v", ErrInvalidConfig, err)
		}
		b.alerts.emails = append(b.alerts.emails, a)
	}
	if cfg.Alert.WebhookURL != "" {
		w, err := notify.NewWebhook(cfg.Alert.WebhookURL)
		if err != nil {
			return nil, fmt.Errorf("%w: mail.sign_in_budget.alert.webhook_url: %v", ErrInvalidConfig, err)
		}
		b.alerts.webhook = w
	}
	return b, nil
}

// halted returns the standing halt of sign-in mail, or nil. It rereads the
// store at most every mailHaltCacheTTL. When it sees a halt it knew of
// cleared, it resets the budget's counts, so sending resumes at once.
func (b *signInBudget) halted(ctx context.Context) *MailHalt {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if b.read && now.Sub(b.cachedAt) < mailHaltCacheTTL {
		return b.cached
	}
	if b.unsaved != nil {
		// The store has no record of this halt, so finding none standing
		// does not mean it was cleared. It was alerted when it tripped.
		b.cachedAt = now
		standing, _, err := b.halts.Halt(ctx, *b.unsaved)
		if err != nil {
			LoggerFromContext(ctx).Error("recording the sign-in mail halt again; this instance stays halted", "error", err)
			return b.cached
		}
		b.cached, b.unsaved = standing, nil
		return b.cached
	}
	h, err := b.halts.Standing(ctx, MailHaltScopeSignIn)
	if err != nil {
		// Keep what was known; the next request tries again.
		LoggerFromContext(ctx).Error("reading the sign-in mail halt", "error", err)
		return b.cached
	}
	if b.cached != nil && h == nil {
		b.resumed(ctx, *b.cached)
	}
	b.cached, b.cachedAt, b.read = h, now, true
	return h
}

// resumed resets the counts after a halt was cleared and records it.
// Called with b.mu held.
func (b *signInBudget) resumed(ctx context.Context, h MailHalt) {
	for _, w := range b.windows {
		if err := b.rates.Reset(ctx, signInBudgetPolicy+":"+w.name); err != nil {
			LoggerFromContext(ctx).Error("resetting the sign-in mail budget", "window", w.name, "error", err)
		}
	}
	LoggerFromContext(ctx).Warn("sign-in mail resumed: the halt was cleared", "halt_id", h.ID)
	b.emit(ctx, &audit.Event{
		EventType: EventMailResumed,
		Action:    "resume",
		Actor:     audit.Actor{Type: actorService},
		Resource:  audit.Resource{Type: "mail", Identifier: MailHaltScopeSignIn},
		Outcome:   audit.OutcomeSuccess,
		Details:   details("halt_id", h.ID.String()),
	})
}

// spend counts one sign-in message against every window. It returns false
// when a window has run out, after recording the halt.
func (b *signInBudget) spend(ctx context.Context) (bool, error) {
	for _, w := range b.windows {
		res, err := ratelimit.Record(ctx, b.rates, signInBudgetPolicy, w.name, w.limit)
		if err != nil {
			return false, fmt.Errorf("counting the sign-in mail budget: %w", err)
		}
		if !res.Allowed {
			b.trip(ctx, w)
			return false, nil
		}
	}
	return true, nil
}

// trip records a halt for window w and, when this instance recorded it,
// alerts. A store failure still halts this instance.
func (b *signInBudget) trip(ctx context.Context, w budgetWindow) {
	logger := LoggerFromContext(ctx)
	h := MailHalt{Scope: MailHaltScopeSignIn, Window: w.name, Limit: w.limit.Rate, HaltedAt: b.now().UTC()}
	standing, created, err := b.halts.Halt(ctx, h)
	b.mu.Lock()
	if err != nil {
		logger.Error("recording the sign-in mail halt; halting this instance until it is recorded", "error", err)
		// Requests that run out together share one unsaved halt, so it is
		// alerted once.
		created = b.unsaved == nil
		if created {
			h.ID = uuid.New()
			b.unsaved = &h
		}
		standing = b.unsaved
	} else {
		b.unsaved = nil
	}
	b.cached, b.cachedAt, b.read = standing, b.now(), true
	b.mu.Unlock()
	if !created {
		return
	}
	logger.Error("sign-in mail halted: its budget ran out",
		"window", standing.Window, "limit", standing.Limit, "halt_id", standing.ID)
	b.emit(ctx, &audit.Event{
		EventType: EventMailHalted,
		Action:    "halt",
		Actor:     audit.Actor{Type: actorService},
		Resource:  audit.Resource{Type: "mail", Identifier: MailHaltScopeSignIn},
		Outcome:   audit.OutcomeFailure,
		Details:   details("halt_id", standing.ID.String(), "window", standing.Window, "limit", standing.Limit),
	})
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mailAlertTimeout)
	defer cancel()
	if b.onHalt != nil {
		b.onHalt(actx, *standing)
	}
	b.alerts.send(actx, *standing)
}

// mailAlerts delivers the alerts of a halt.
type mailAlerts struct {
	mailer  *mailer
	emails  []omnimail.Address
	webhook *notify.Webhook
	logger  *slog.Logger
}

// ClearCommandHint is the command an alert tells the operator to run.
const ClearCommandHint = "systemauth mail halt clear --by <your name> (or the same command of the application that embeds SystemAuth)"

// alertText is the body of a halt's alert; it names no address or code.
func alertText(product string, h MailHalt) (title, text string, fields []notify.Field) {
	title = product + ": sign-in mail halted"
	period := "daily"
	if h.Window == MailBudgetWindowHour {
		period = "hourly"
	}
	text = "SystemAuth stopped sending sign-in mail because its " + period +
		" budget ran out. Email sign-in, and social sign-ins that need an email verified by mail, are unavailable; other sign-in methods still work. " +
		"This usually means someone is requesting sign-in mail for addresses that did not ask for it. Review the security event log, then clear the halt."
	fields = []notify.Field{
		{Name: "Budget", Value: strconv.Itoa(h.Limit) + " per " + h.Window},
		{Name: "Halted at", Value: h.HaltedAt.UTC().Format(time.RFC3339)},
		{Name: "Halt", Value: h.ID.String()},
		{Name: "Clear with", Value: ClearCommandHint},
	}
	return title, text, fields
}

// send delivers every configured alert, logging the ones that fail.
func (a mailAlerts) send(ctx context.Context, h MailHalt) {
	product := "SystemAuth"
	if a.mailer != nil && a.mailer.product != "" {
		product = a.mailer.product
	}
	title, text, fields := alertText(product, h)
	if a.webhook != nil {
		if err := a.webhook.Notify(ctx, notify.Notice{Title: title, Text: text, Fields: fields, Level: notify.LevelCritical}); err != nil {
			a.logger.Error("sending the sign-in mail halt alert to the webhook", "error", err)
		}
	}
	if len(a.emails) == 0 || a.mailer == nil {
		return
	}
	var body strings.Builder
	body.WriteString(text + "\n\n")
	for _, f := range fields {
		body.WriteString(f.Name + ": " + f.Value + "\n")
	}
	msg := &omnimail.Message{
		From:    a.mailer.from,
		To:      slices.Clone(a.emails),
		Subject: title,
		Text:    body.String(),
		Tags:    map[string]string{"systemauth": "mail_halt_alert"},
	}
	if _, err := a.mailer.sender.Send(ctx, msg); err != nil {
		a.logger.Error("mailing the sign-in mail halt alert", "error", err)
	}
}
