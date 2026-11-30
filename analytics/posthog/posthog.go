// Package posthog sends analytics events to PostHog.
package posthog

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/plexusone/systemforge/analytics"
)

// DefaultHost is PostHog Cloud EU's ingestion host.
const DefaultHost = "https://eu.i.posthog.com"

// DefaultLib is the default of PostHog's $lib property.
const DefaultLib = "systemforge-analytics"

// Environment variables read by [FromEnv].
const (
	EnvSwitch = "TELEMETRY"        // "off" disables analytics
	EnvToken  = "TELEMETRY_TOKEN"  //nolint:gosec // G101: variable name, not a credential
	EnvHost   = "TELEMETRY_HOST"   // default DefaultHost
	EnvIDKey  = "TELEMETRY_ID_KEY" //nolint:gosec // G101: variable name, not a credential
)

// batchPath is PostHog's batch capture endpoint.
const batchPath = "/batch/"

// Sender sends to one PostHog project.
type Sender struct {
	// Token is the project token (phc_...). It is public by design.
	Token string
	// Host is the ingestion host; default [DefaultHost].
	Host string
	// Lib identifies the sender in PostHog's $lib property; default
	// [DefaultLib].
	Lib string
	// HTTPClient defaults to [http.DefaultClient]; the analytics client
	// bounds each send.
	HTTPClient *http.Client
}

var _ analytics.Sender = Sender{}

type message struct {
	UUID       string         `json:"uuid"`
	Event      string         `json:"event"`
	DistinctID string         `json:"distinct_id"`
	Properties map[string]any `json:"properties"`
	Timestamp  string         `json:"timestamp"`
}

type batch struct {
	APIKey string    `json:"api_key"`
	Batch  []message `json:"batch"`
}

// Send implements [analytics.Sender].
func (s Sender) Send(ctx context.Context, msgs []analytics.Message) error {
	host, lib, httpClient := s.Host, s.Lib, s.HTTPClient
	if host == "" {
		host = DefaultHost
	}
	if lib == "" {
		lib = DefaultLib
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	b := batch{APIKey: s.Token, Batch: make([]message, 0, len(msgs))}
	for _, m := range msgs {
		props := make(map[string]any, len(m.Properties)+3)
		for k, v := range m.Properties {
			props[k] = v
		}
		props["$lib"] = lib
		props["$geoip_disable"] = true           // the address is the server's, not the person's
		props["$process_person_profile"] = false // count people without keeping a profile of each
		b.Batch = append(b.Batch, message{
			UUID: m.ID, Event: m.Event, DistinctID: m.DistinctID, Properties: props,
			Timestamp: m.Time.UTC().Format(time.RFC3339Nano),
		})
	}
	body, err := json.Marshal(b) //nolint:gosec // G117: the project token is public by design and PostHog requires it in the body
	if err != nil {
		return fmt.Errorf("encoding the batch: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(host, "/")+batchPath, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("building the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("sending: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // the body is drained and only read for the status
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)); err != nil {
		return fmt.Errorf("reading the response: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("PostHog answered %s", resp.Status)
	}
	return nil
}

// FromEnv reads a sender and the ID key, for [analytics.Config], from the
// environment. The key is hex, as `openssl rand -hex 32` prints it. With
// TELEMETRY=off or no token the sender is nil, which turns analytics off,
// and the key is not read.
func FromEnv() (analytics.Sender, []byte, error) {
	token := strings.TrimSpace(os.Getenv(EnvToken))
	if token == "" || strings.EqualFold(strings.TrimSpace(os.Getenv(EnvSwitch)), "off") {
		return nil, nil, nil
	}
	key, err := hex.DecodeString(strings.TrimSpace(os.Getenv(EnvIDKey)))
	if err != nil {
		// The decoding error can quote a character of the key.
		return nil, nil, fmt.Errorf("%w: %s is not hex", analytics.ErrConfig, EnvIDKey)
	}
	return Sender{Token: token, Host: strings.TrimSpace(os.Getenv(EnvHost))}, key, nil
}
