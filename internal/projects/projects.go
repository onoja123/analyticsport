package projects

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
)

type TrackingMode string

const (
	TrackingModeAnonymous TrackingMode = "anonymous"

	TrackingModeCookie TrackingMode = "cookie"

	TrackingModeNoCookie TrackingMode = "no_cookie"
)

func ParseTrackingMode(raw string) (TrackingMode, error) {
	switch TrackingMode(raw) {
	case TrackingModeAnonymous:
		return TrackingModeAnonymous, nil
	case TrackingModeCookie:
		return TrackingModeCookie, nil
	case TrackingModeNoCookie:
		return TrackingModeNoCookie, nil
	default:
		return "", apperr.Validation(fmt.Sprintf("Tracking mode must be one of anonymous, cookie, no_cookie (got %q).", raw))
	}
}

type Project struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	Name           string
	Slug           string
	TrackingID     string
	Timezone       string
	TrackingMode   TrackingMode
	BotFiltering   bool
	EnforceDomains bool
	RetentionDays  *int
	FirstEventAt   *time.Time
	LastEventAt    *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time

	trackingSalt string
}

func (p *Project) TrackingSalt() string { return p.trackingSalt }

func (p *Project) Location() *time.Location {
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

func (p *Project) LocalDate(t time.Time) time.Time {
	local := t.In(p.Location())
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

type Domain struct {
	ID                uuid.UUID
	ProjectID         uuid.UUID
	Domain            string
	Verified          bool
	VerificationToken string
	VerifiedAt        *time.Time
	CreatedAt         time.Time
}

const (
	MaxNameLength     = 120
	MinSlugLength     = 2
	MaxSlugLength     = 60
	MaxDomainLength   = 253
	TrackingIDPrefix  = "prj_"
	trackingIDEntropy = 16
	saltEntropy       = 32
)

var (
	slugPattern   = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	domainPattern = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
)

func ValidateName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return apperr.Validation("Name is required.")
	case len(name) > MaxNameLength:
		return apperr.Validation(fmt.Sprintf("Name must be at most %d characters.", MaxNameLength))
	}
	return nil
}

func ValidateSlug(slug string) error {
	switch {
	case len(slug) < MinSlugLength || len(slug) > MaxSlugLength:
		return apperr.Validation(fmt.Sprintf("Slug must be between %d and %d characters.", MinSlugLength, MaxSlugLength))
	case !slugPattern.MatchString(slug):
		return apperr.Validation("Slug may only contain lowercase letters, digits and single hyphens.")
	}
	return nil
}

func ValidateTimezone(tz string) error {
	if tz == "" {
		return apperr.Validation("Timezone is required.")
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return apperr.Validation(fmt.Sprintf("Timezone %q is not a known IANA timezone.", tz))
	}
	return nil
}

func NormalizeDomain(raw string) (string, error) {
	value := strings.TrimSpace(strings.ToLower(raw))
	if value == "" {
		return "", apperr.New(apperr.CodeInvalidDomain, 422, "Domain is required.")
	}
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Hostname() == "" {
			return "", apperr.New(apperr.CodeInvalidDomain, 422, fmt.Sprintf("%q is not a valid domain.", raw))
		}
		value = parsed.Hostname()
	}
	value = strings.TrimSuffix(value, ".")
	if host, _, found := strings.Cut(value, ":"); found {
		value = host
	}
	value = strings.TrimPrefix(value, "www.")

	if len(value) > MaxDomainLength || !domainPattern.MatchString(value) {
		return "", apperr.New(apperr.CodeInvalidDomain, 422, fmt.Sprintf("%q is not a valid domain.", raw))
	}
	return value, nil
}

func ValidateRetentionDays(days *int) error {
	if days == nil {
		return nil
	}
	const maxRetentionDays = 3650
	if *days <= 0 || *days > maxRetentionDays {
		return apperr.Validation(fmt.Sprintf("Retention must be between 1 and %d days, or null for unlimited.", maxRetentionDays))
	}
	return nil
}
