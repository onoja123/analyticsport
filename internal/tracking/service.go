package tracking

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/ratelimit"
	"github.com/onoja123/analyticsport/internal/usage"
	"github.com/onoja123/analyticsport/pkg/crypto"
	"github.com/onoja123/analyticsport/pkg/logger"
)

type Aggregation interface {
	ScheduleTrackedAggregation(ctx context.Context, projectID uuid.UUID, day time.Time) error
}

type Service struct {
	projects  *projects.Store
	domains   *projects.DomainStore
	events    *analytics.EventStore
	resolver  *Resolver
	limiter   *ratelimit.Limiter
	extractor *Extractor
	usage     *usage.Recorder
	aggregate Aggregation
	cfg       config.Tracking

	cache *projectCache
}

func NewService(
	projectStore *projects.Store,
	domainStore *projects.DomainStore,
	events *analytics.EventStore,
	resolver *Resolver,
	limiter *ratelimit.Limiter,
	extractor *Extractor,
	usageRecorder *usage.Recorder,
	aggregation Aggregation,
	cfg config.Tracking,
) *Service {
	return &Service{
		projects:  projectStore,
		domains:   domainStore,
		events:    events,
		resolver:  resolver,
		limiter:   limiter,
		extractor: extractor,
		usage:     usageRecorder,
		aggregate: aggregation,
		cfg:       cfg,
		cache:     newProjectCache(projectCacheTTL),
	}
}

type Rejection struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
	Code   string `json:"code"`
}

type CollectResult struct {
	Accepted   int         `json:"accepted"`
	Duplicates int         `json:"duplicates"`
	Rejected   []Rejection `json:"rejected,omitempty"`
	Warnings   []string    `json:"warnings,omitempty"`
}

const (
	reasonBotFiltered   = "bot_filtered"
	reasonDomainBlocked = "domain_not_allowed"
	reasonInvalid       = "invalid_event"
)

func (s *Service) Collect(ctx context.Context, trackingID string, incoming []IncomingEvent, client ClientContext) (*CollectResult, error) {
	if len(incoming) == 0 {
		return nil, apperr.Validation("At least one event is required.")
	}
	if len(incoming) > s.cfg.MaxEventsPerBatch {
		return nil, apperr.Validation(fmt.Sprintf("At most %d events may be sent in one request.", s.cfg.MaxEventsPerBatch))
	}

	project, err := s.resolveProject(ctx, trackingID)
	if err != nil {
		return nil, err
	}
	ctx = logger.WithField(ctx, logger.FieldProjectID, project.ID.String())

	if err := s.checkRateLimit(ctx, project.ID, client); err != nil {
		return nil, err
	}

	result := &CollectResult{}
	now := time.Now().UTC()

	if s.cfg.BotFiltering && project.BotFiltering && IsBot(client.UserAgent) {
		s.recordUsage(ctx, project, usage.Counters{EventsReceived: int64(len(incoming)), EventsRejected: int64(len(incoming))})
		for i := range incoming {
			result.Rejected = append(result.Rejected, Rejection{Index: i, Code: reasonBotFiltered, Reason: "The request looks automated."})
		}
		return result, nil
	}

	allowedDomains, err := s.allowedDomains(ctx, project)
	if err != nil {
		return nil, err
	}

	agent := ParseUserAgent(client.UserAgent)
	events := make([]analytics.Event, 0, len(incoming))
	days := make(map[time.Time]struct{}, 2)

	for i, raw := range incoming {
		if raw.Type == "" {
			raw.Type = string(analytics.EventPageView)
		}

		event, warning, err := s.buildEvent(ctx, project, raw, client, agent, allowedDomains, now)
		if err != nil {
			appErr := apperr.From(err)
			code := reasonInvalid
			if appErr.Code == apperr.CodeForbidden {
				code = reasonDomainBlocked
			}
			result.Rejected = append(result.Rejected, Rejection{Index: i, Code: code, Reason: appErr.Message})
			continue
		}
		if warning != "" {
			result.Warnings = append(result.Warnings, warning)
		}
		events = append(events, *event)
		days[event.LocalDate] = struct{}{}
	}

	if len(events) == 0 {
		s.recordUsage(ctx, project, usage.Counters{EventsReceived: int64(len(incoming)), EventsRejected: int64(len(result.Rejected))})
		return result, nil
	}

	stored, err := s.events.InsertBatch(ctx, events)
	if err != nil {
		return nil, err
	}
	result.Accepted = int(stored)
	result.Duplicates = len(events) - int(stored)

	if err := s.projects.TouchEventTimestamps(ctx, project.ID, now); err != nil {

		logger.From(ctx).ErrorContext(ctx, "update project event timestamps", slog.String("error", err.Error()))
	}
	s.markDomainsVerified(ctx, project.ID, events)
	s.scheduleAggregation(ctx, project.ID, days)

	s.recordUsage(ctx, project, usage.Counters{
		EventsReceived: int64(len(incoming)),
		EventsStored:   stored,
		EventsRejected: int64(len(result.Rejected)),
	})
	return result, nil
}

func (s *Service) buildEvent(
	ctx context.Context,
	project *projects.Project,
	raw IncomingEvent,
	client ClientContext,
	agent Client,
	allowedDomains []string,
	now time.Time,
) (*analytics.Event, string, error) {
	normalizedEvent, err := normalize(raw, now)
	if err != nil {
		return nil, "", err
	}

	if err := checkDomain(normalizedEvent.Hostname, allowedDomains, project.EnforceDomains); err != nil {
		return nil, "", err
	}

	localDate := project.LocalDate(normalizedEvent.OccurredAt)
	identity := s.resolver.Resolve(ctx, project, client, localDate, raw.VisitorID, raw.SessionID)

	dedupeKey := raw.EventID
	if dedupeKey != "" {
		dedupeKey = crypto.HashHex("client-event", project.ID.String(), dedupeKey)
	} else {
		dedupeKey = analytics.DedupeKeyForTrackedEvent(
			identity.VisitorID, identity.SessionID, normalizedEvent.Path,
			normalizedEvent.EventType, normalizedEvent.EventName, normalizedEvent.OccurredAt)
	}

	event := &analytics.Event{
		ID:             uuid.New(),
		ProjectID:      project.ID,
		Timestamp:      normalizedEvent.OccurredAt,
		LocalDate:      localDate,
		EventType:      normalizedEvent.EventType,
		EventName:      normalizedEvent.EventName,
		Path:           normalizedEvent.Path,
		URL:            normalizedEvent.URL,
		Hostname:       normalizedEvent.Hostname,
		Referrer:       normalizedEvent.Referrer,
		ReferrerHost:   normalizedEvent.ReferrerHost,
		Country:        client.Country,
		Region:         client.Region,
		City:           client.City,
		DeviceType:     agent.DeviceType,
		Browser:        agent.Browser,
		BrowserVersion: agent.BrowserVersion,
		OS:             agent.OS,
		ScreenWidth:    normalizedEvent.ScreenWidth,
		ScreenHeight:   normalizedEvent.ScreenHeight,
		Language:       normalizedEvent.Language,
		ClientTZ:       normalizedEvent.ClientTZ,
		SessionID:      identity.SessionID,
		VisitorID:      identity.VisitorID,
		Source:         normalizedEvent.Source,
		Medium:         normalizedEvent.Medium,
		Campaign:       normalizedEvent.Campaign,
		Origin:         analytics.OriginTracked,
		Provider:       analytics.ProviderAnalyticsPort,
		DedupeKey:      dedupeKey,
		Metadata:       normalizedEvent.Metadata,
	}

	var warning string
	if normalizedEvent.ClockAdjusted {
		warning = "An event timestamp was more than 24 hours from server time and was replaced with the time of receipt."
	}
	return event, warning, nil
}

func checkDomain(hostname string, allowed []string, enforce bool) error {
	if !enforce || hostname == "" {
		return nil
	}
	candidate := strings.TrimPrefix(strings.ToLower(hostname), "www.")
	for _, domain := range allowed {
		if candidate == domain || strings.HasSuffix(candidate, "."+domain) {
			return nil
		}
	}
	return apperr.Forbidden(fmt.Sprintf("Events from %q are not allowed for this project.", hostname))
}

func (s *Service) markDomainsVerified(ctx context.Context, projectID uuid.UUID, events []analytics.Event) {
	seen := make(map[string]struct{}, 1)
	for _, e := range events {
		host := strings.TrimPrefix(e.Hostname, "www.")
		if host == "" {
			continue
		}
		if _, done := seen[host]; done {
			continue
		}
		seen[host] = struct{}{}
		if err := s.domains.MarkVerified(ctx, projectID, host); err != nil {
			logger.From(ctx).WarnContext(ctx, "mark domain verified", slog.String("error", err.Error()))
		}
	}
}

func (s *Service) scheduleAggregation(ctx context.Context, projectID uuid.UUID, days map[time.Time]struct{}) {
	for day := range days {
		if err := s.aggregate.ScheduleTrackedAggregation(ctx, projectID, day); err != nil {
			logger.From(ctx).ErrorContext(ctx, "schedule tracked aggregation",
				slog.String("error", err.Error()), slog.String("date", analytics.FormatDate(day)))
		}
	}
}

func (s *Service) recordUsage(ctx context.Context, project *projects.Project, counters usage.Counters) {
	if err := s.usage.Add(ctx, project.OrganizationID, project.LocalDate(time.Now().UTC()), counters); err != nil {
		logger.From(ctx).ErrorContext(ctx, "record tracking usage", slog.String("error", err.Error()))
	}
}

func (s *Service) checkRateLimit(ctx context.Context, projectID uuid.UUID, client ClientContext) error {
	key := projectID.String() + ":" + crypto.HashHex("collect", client.IP)[:16]
	result, err := s.limiter.Allow(ctx, key, s.cfg.CollectRateLimit.Requests, s.cfg.CollectRateLimit.Window)
	if err != nil {
		return fmt.Errorf("check collect rate limit: %w", err)
	}
	if !result.Allowed {
		return apperr.New(apperr.CodeRateLimited, 429, "Too many events. Slow down.").
			WithDetail("retry_after_seconds", int(result.RetryAfter.Seconds()+1))
	}
	return nil
}

func (s *Service) allowedDomains(ctx context.Context, project *projects.Project) ([]string, error) {
	if !project.EnforceDomains {
		return nil, nil
	}
	domains, err := s.domains.ListNames(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	return domains, nil
}

func (s *Service) resolveProject(ctx context.Context, trackingID string) (*projects.Project, error) {
	if !strings.HasPrefix(trackingID, projects.TrackingIDPrefix) || len(trackingID) > 128 {
		return nil, apperr.NotFound("Project")
	}
	if project, ok := s.cache.get(trackingID); ok {
		return project, nil
	}

	project, err := s.projects.ByTrackingID(ctx, trackingID)
	if err != nil {
		return nil, err
	}
	s.cache.put(trackingID, project)
	return project, nil
}

const projectCacheTTL = 30 * time.Second

type projectCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[string]cacheEntry
}

type cacheEntry struct {
	project   *projects.Project
	expiresAt time.Time
}

func newProjectCache(ttl time.Duration) *projectCache {
	return &projectCache{ttl: ttl, entries: make(map[string]cacheEntry)}
}

const maxCachedProjects = 10000

func (c *projectCache) get(trackingID string) (*projects.Project, bool) {
	c.mu.RLock()
	entry, ok := c.entries[trackingID]
	c.mu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	return entry.project, true
}

func (c *projectCache) put(trackingID string, project *projects.Project) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxCachedProjects {
		c.entries = make(map[string]cacheEntry, maxCachedProjects/2)
	}
	c.entries[trackingID] = cacheEntry{project: project, expiresAt: time.Now().Add(c.ttl)}
}

func (s *Service) Invalidate(trackingID string) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	delete(s.cache.entries, trackingID)
}
