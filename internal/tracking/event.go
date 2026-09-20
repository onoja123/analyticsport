package tracking

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
)

type IncomingEvent struct {
	ProjectID string         `json:"project_id"`
	Type      string         `json:"type"`
	Name      string         `json:"name,omitempty"`
	Timestamp string         `json:"timestamp,omitempty"`
	URL       string         `json:"url,omitempty"`
	Path      string         `json:"path,omitempty"`
	Referrer  string         `json:"referrer,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
	VisitorID string         `json:"visitor_id,omitempty"`
	EventID   string         `json:"event_id,omitempty"`
	Language  string         `json:"language,omitempty"`
	Timezone  string         `json:"timezone,omitempty"`
	Screen    *Screen        `json:"screen,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

type Screen struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

const (
	MaxPathLength      = 2048
	MaxURLLength       = 2048
	MaxReferrerLength  = 2048
	MaxNameLength      = 120
	MaxIdentifierLen   = 128
	MaxLanguageLength  = 35
	MaxTimezoneLength  = 64
	MaxMetadataEntries = 20
	MaxMetadataKeyLen  = 60
	MaxMetadataValLen  = 500
	MaxScreenDimension = 20000

	maxClockSkew = 24 * time.Hour
)

type normalized struct {
	EventType    analytics.EventType
	EventName    string
	OccurredAt   time.Time
	Path         string
	URL          string
	Hostname     string
	Referrer     string
	ReferrerHost string
	Source       string
	Medium       string
	Campaign     string
	Language     string
	ClientTZ     string
	ScreenWidth  *int
	ScreenHeight *int
	Metadata     map[string]any

	ClockAdjusted bool
}

func normalize(e IncomingEvent, now time.Time) (normalized, error) {
	out := normalized{OccurredAt: now}

	eventType, err := analytics.ParseEventType(e.Type)
	if err != nil {
		return normalized{}, err
	}
	out.EventType = eventType

	name := strings.TrimSpace(e.Name)
	if eventType == analytics.EventCustom {
		if name == "" {
			return normalized{}, apperr.Validation("A custom event requires a name.")
		}
		if len(name) > MaxNameLength {
			return normalized{}, apperr.Validation(fmt.Sprintf("Event name must be at most %d characters.", MaxNameLength))
		}
	}
	out.EventName = name

	if e.Timestamp != "" {
		parsed, err := time.Parse(time.RFC3339, e.Timestamp)
		if err != nil {
			return normalized{}, apperr.Validation("Timestamp must be an RFC 3339 instant.")
		}
		delta := now.Sub(parsed)
		if delta < 0 {
			delta = -delta
		}
		if delta > maxClockSkew {
			out.ClockAdjusted = true
		} else {
			out.OccurredAt = parsed.UTC()
		}
	}

	if err := out.applyLocation(e); err != nil {
		return normalized{}, err
	}
	if err := out.applyReferrer(e.Referrer); err != nil {
		return normalized{}, err
	}

	if len(e.Language) > MaxLanguageLength {
		return normalized{}, apperr.Validation(fmt.Sprintf("Language must be at most %d characters.", MaxLanguageLength))
	}
	out.Language = strings.TrimSpace(e.Language)

	if len(e.Timezone) > MaxTimezoneLength {
		return normalized{}, apperr.Validation(fmt.Sprintf("Timezone must be at most %d characters.", MaxTimezoneLength))
	}
	out.ClientTZ = strings.TrimSpace(e.Timezone)

	if e.Screen != nil {
		if e.Screen.Width < 0 || e.Screen.Width > MaxScreenDimension ||
			e.Screen.Height < 0 || e.Screen.Height > MaxScreenDimension {
			return normalized{}, apperr.Validation(fmt.Sprintf("Screen dimensions must be between 0 and %d.", MaxScreenDimension))
		}
		if e.Screen.Width > 0 {
			width := e.Screen.Width
			out.ScreenWidth = &width
		}
		if e.Screen.Height > 0 {
			height := e.Screen.Height
			out.ScreenHeight = &height
		}
	}

	metadata, err := validateMetadata(e.Metadata)
	if err != nil {
		return normalized{}, err
	}
	out.Metadata = metadata

	for label, value := range map[string]string{
		"session_id": e.SessionID,
		"visitor_id": e.VisitorID,
		"event_id":   e.EventID,
	} {
		if len(value) > MaxIdentifierLen {
			return normalized{}, apperr.Validation(fmt.Sprintf("%s must be at most %d characters.", label, MaxIdentifierLen))
		}
	}
	return out, nil
}

func (n *normalized) applyLocation(e IncomingEvent) error {
	rawURL := strings.TrimSpace(e.URL)
	if len(rawURL) > MaxURLLength {
		return apperr.Validation(fmt.Sprintf("URL must be at most %d characters.", MaxURLLength))
	}

	if rawURL != "" {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Host == "" {
			return apperr.Validation("URL must be an absolute URL.")
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return apperr.Validation("URL must use the http or https scheme.")
		}
		n.URL = rawURL
		n.Hostname = strings.ToLower(parsed.Hostname())
		n.Path = normalizePath(parsed.Path)
		query := parsed.Query()
		n.Source = truncate(query.Get("utm_source"), MaxNameLength)
		n.Medium = truncate(query.Get("utm_medium"), MaxNameLength)
		n.Campaign = truncate(query.Get("utm_campaign"), MaxNameLength)
	}

	if n.Path == "" {
		path := strings.TrimSpace(e.Path)
		if len(path) > MaxPathLength {
			return apperr.Validation(fmt.Sprintf("Path must be at most %d characters.", MaxPathLength))
		}
		n.Path = normalizePath(path)
	}
	if n.Path == "" {
		return apperr.Validation("Either a url or a path is required.")
	}
	return nil
}

func (n *normalized) applyReferrer(raw string) error {
	referrer := strings.TrimSpace(raw)
	if referrer == "" {
		return nil
	}
	if len(referrer) > MaxReferrerLength {
		return apperr.Validation(fmt.Sprintf("Referrer must be at most %d characters.", MaxReferrerLength))
	}
	parsed, err := url.Parse(referrer)
	if err != nil {
		return apperr.Validation("Referrer must be a valid URL.")
	}
	n.Referrer = referrer
	n.ReferrerHost = strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	return nil
}

func normalizePath(raw string) string {
	path := strings.TrimSpace(raw)
	if path == "" {
		return ""
	}
	if idx := strings.IndexAny(path, "?#"); idx >= 0 {
		path = path[:idx]
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if len(path) > 1 {
		path = strings.TrimRight(path, "/")
		if path == "" {
			path = "/"
		}
	}
	return truncate(path, MaxPathLength)
}

func validateMetadata(metadata map[string]any) (map[string]any, error) {
	if len(metadata) == 0 {
		return nil, nil
	}
	if len(metadata) > MaxMetadataEntries {
		return nil, apperr.Validation(fmt.Sprintf("At most %d metadata entries are allowed.", MaxMetadataEntries))
	}

	out := make(map[string]any, len(metadata))
	for key, value := range metadata {
		if len(key) > MaxMetadataKeyLen {
			return nil, apperr.Validation(fmt.Sprintf("Metadata keys must be at most %d characters.", MaxMetadataKeyLen))
		}
		switch typed := value.(type) {
		case string:
			if len(typed) > MaxMetadataValLen {
				return nil, apperr.Validation(fmt.Sprintf("Metadata value for %q must be at most %d characters.", key, MaxMetadataValLen))
			}
			out[key] = typed
		case float64, bool, nil:
			out[key] = typed
		default:
			return nil, apperr.Validation(fmt.Sprintf("Metadata value for %q must be a string, number or boolean.", key))
		}
	}
	return out, nil
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit]
}
