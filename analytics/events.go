package analytics

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Events every application can report.
const (
	EventSignupCompleted      = "signup_completed"
	EventActivated            = "activated"
	EventFeatureUsed          = "feature_used"
	EventSubscriptionStarted  = "subscription_started"
	EventSubscriptionCanceled = "subscription_canceled"
	EventSupportCaseCreated   = "support_case_created"
)

// Events maps each registered event name to its allowed properties.
type Events map[string][]string

// StandardEvents returns the events every application can report and their
// properties. The site, the surface and the hashed organization are added to
// every event and are not listed.
func StandardEvents() Events {
	return Events{
		EventSignupCompleted:      {"plan"},
		EventActivated:            {},
		EventFeatureUsed:          {"feature"},
		EventSubscriptionStarted:  {"plan"},
		EventSubscriptionCanceled: {"plan"},
		EventSupportCaseCreated:   {"category"},
	}
}

// MergeEvents combines registries. An event in more than one is an error,
// so that an application cannot widen another registry's event by accident.
func MergeEvents(registries ...Events) (Events, error) {
	out := Events{}
	for _, r := range registries {
		for _, name := range slices.Sorted(maps.Keys(r)) {
			if _, ok := out[name]; ok {
				return nil, fmt.Errorf("%w: event %s is registered twice", ErrConfig, name)
			}
			out[name] = slices.Clone(r[name])
		}
	}
	return out, nil
}

// reserved properties are set by the client, never by an event.
var reserved = []string{"site", "surface", "org_id"}

// personal lists name parts that suggest personal data. A property whose
// name contains one of them, as a whole underscore-separated part, cannot be
// registered.
var personal = []string{
	"email", "mail", "name", "phone", "address", "ip", "street", "zip",
	"postcode", "birthday", "dob", "ssn", "password", "token", "user",
}

func looksPersonal(prop string) bool {
	for part := range strings.SplitSeq(strings.ToLower(prop), "_") {
		if slices.Contains(personal, part) {
			return true
		}
	}
	return false
}

// Validate rejects a registry with no events, a malformed name, a reserved
// property, or a property that looks like personal data.
func (r Events) Validate() error {
	if len(r) == 0 {
		return fmt.Errorf("%w: no events are registered", ErrConfig)
	}
	for _, name := range slices.Sorted(maps.Keys(r)) {
		if !validName(name) {
			return fmt.Errorf("%w: event name %q must be lowercase letters, digits and underscores", ErrConfig, name)
		}
		for _, p := range r[name] {
			switch {
			case !validName(p):
				return fmt.Errorf("%w: property %q of %s must be lowercase letters, digits and underscores", ErrConfig, p, name)
			case slices.Contains(reserved, p):
				return fmt.Errorf("%w: property %q of %s is set by the client", ErrConfig, p, name)
			case looksPersonal(p):
				return fmt.Errorf("%w: property %q of %s looks like personal data", ErrConfig, p, name)
			}
		}
	}
	return nil
}

// Check returns e's registered properties that may be sent, with why each
// other one was removed, by property name. It fails if e may not be sent at
// all. A string longer than maxValueLen bytes is removed.
func (r Events) Check(e Event, maxValueLen int) (props map[string]any, removed map[string]string, err error) {
	allowed, ok := r[e.Name]
	switch {
	case !ok:
		return nil, nil, fmt.Errorf("not a registered event")
	case !validName(e.Site):
		return nil, nil, fmt.Errorf("site is missing or malformed")
	case e.PrincipalID == "":
		return nil, nil, fmt.Errorf("no principal")
	}
	props, removed = map[string]any{}, map[string]string{}
	for k, v := range e.Props {
		if reason := rejectProp(allowed, k, v, maxValueLen); reason != "" {
			removed[k] = reason
			continue
		}
		props[k] = v
	}
	return props, removed, nil
}

func rejectProp(allowed []string, k string, v any, maxValueLen int) string {
	if !slices.Contains(allowed, k) {
		return "not registered for this event"
	}
	switch v := v.(type) {
	case string:
		if len(v) > maxValueLen {
			return "value too long"
		}
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
	case float32:
		return rejectFloat(float64(v))
	case float64:
		return rejectFloat(v)
	default:
		return "value is not a string, boolean or number"
	}
	return ""
}

// rejectFloat refuses what JSON cannot carry: one such value would fail the
// encoding of the whole batch it is sent in.
func rejectFloat(v float64) string {
	if v-v != 0 { // NaN or an infinity
		return "value is not a finite number"
	}
	return ""
}

func validName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}
