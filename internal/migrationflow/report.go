package migrationflow

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/providers"
)

const reportWindow = 5 * 365 * 24 * time.Hour

func (s *Service) Report(ctx context.Context, userID, projectID, migrationID uuid.UUID) (*Report, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics)
	if err != nil {
		return nil, err
	}
	migration, err := s.store.ByProjectAndID(ctx, projectID, migrationID)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	loc := access.Project.Location()
	fullRange := analytics.DateRange{
		From: access.Project.LocalDate(now.Add(-reportWindow)),
		To:   access.Project.LocalDate(now),
	}

	overview, err := s.queries.Overview(ctx, projectID, fullRange)
	if err != nil {
		return nil, err
	}
	trackingStatus := s.projects.TrackingStatusFor(access.Project, now)

	report := &Report{
		Migration:         migration,
		HistoryImported:   overview.Imported.PageViews.Value > 0,
		ImportedPageViews: overview.Imported.PageViews.Value,
		TrackedPageViews:  overview.Tracked.PageViews.Value,
		TrackingStatus:    trackingStatus.Status,
		FirstTrackedEvent: access.Project.FirstEventAt,
	}
	report.AnalyticsContinuity = report.HistoryImported && trackingStatus.Status != "waiting"

	report.Warnings = s.warnings(migration, report, access.Project.FirstEventAt, loc)
	report.Gap = s.gap(ctx, projectID, access.Project.FirstEventAt, loc)
	return report, nil
}

func (s *Service) warnings(migration *Migration, report *Report, firstEvent *time.Time, loc *time.Location) []string {
	var warnings []string

	if !report.HistoryImported {
		warnings = append(warnings, "No historical analytics have been imported for this project, so the timeline starts when AnalyticsPort tracking began.")
	}
	if firstEvent == nil {
		warnings = append(warnings, "No tracked event has arrived yet. Confirm the tracking snippet is installed on the deployed site.")
	}
	if migration.MigrationAt == nil {
		warnings = append(warnings, "The migration timestamp has not been confirmed, so the dashboard cannot draw the boundary between imported and tracked data.")
	} else if firstEvent != nil {
		delta := firstEvent.Sub(*migration.MigrationAt)
		const suspiciousSkew = 7 * 24 * time.Hour
		if delta < -suspiciousSkew || delta > suspiciousSkew {
			warnings = append(warnings, fmt.Sprintf(
				"The first tracked event (%s) is more than a week from the confirmed migration timestamp (%s). Check that the timestamp is correct.",
				firstEvent.In(loc).Format(time.RFC3339), migration.MigrationAt.In(loc).Format(time.RFC3339)))
		}
	}

	if sourceCollectsIndependently(migration.SourceProvider) {
		warnings = append(warnings, fmt.Sprintf(
			"%s may still be collecting analytics for this site. AnalyticsPort does not delete or disable it. Turn it off, or treat the two dashboards as separate datasets rather than comparing them.",
			migration.SourceProvider))
	}
	if sourceCollectsIndependently(migration.DestinationProvider) {
		warnings = append(warnings, fmt.Sprintf(
			"%s has its own analytics product. If it is enabled alongside the AnalyticsPort tracker the same traffic is counted twice, in two systems that will not agree.",
			migration.DestinationProvider))
	}
	return warnings
}

func sourceCollectsIndependently(name providers.Name) bool {
	switch name {
	case providers.NameVercel, providers.NameNetlify, providers.NameCloudflare, providers.NameBrimble:
		return true
	default:
		return false
	}
}

func (s *Service) gap(ctx context.Context, projectID uuid.UUID, firstEvent *time.Time, loc *time.Location) *Gap {
	if firstEvent == nil {
		return nil
	}

	lastImported, err := s.lastImportedDate(ctx, projectID)
	if err != nil || lastImported == nil {
		return nil
	}

	firstTracked := firstEvent.In(loc)
	firstTrackedDate := time.Date(firstTracked.Year(), firstTracked.Month(), firstTracked.Day(), 0, 0, 0, 0, time.UTC)

	gapStart := lastImported.AddDate(0, 0, 1)
	if !gapStart.Before(firstTrackedDate) {
		return nil
	}
	gapEnd := firstTrackedDate.AddDate(0, 0, -1)
	days := int(gapEnd.Sub(gapStart).Hours()/24) + 1

	return &Gap{
		From: analytics.FormatDate(gapStart),
		To:   analytics.FormatDate(gapEnd),
		Days: days,
	}
}

func (s *Service) lastImportedDate(ctx context.Context, projectID uuid.UUID) (*time.Time, error) {
	return s.queries.LastDateForOrigin(ctx, projectID, analytics.OriginImported)
}
