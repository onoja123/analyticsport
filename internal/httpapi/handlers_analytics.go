package httpapi

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/projects"
)

var (
	dimensionPages     = analytics.DimensionPath
	dimensionCountries = analytics.DimensionCountry
	dimensionReferrers = analytics.DimensionReferrer
	dimensionDevices   = analytics.DimensionDevice
	dimensionBrowsers  = analytics.DimensionBrowser
	dimensionOS        = analytics.DimensionOS
)

type periodResponse struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Timezone string `json:"timezone"`
}

type overviewResponse struct {
	ProjectID string                             `json:"project_id"`
	Period    periodResponse                     `json:"period"`
	Metrics   analytics.OriginMetrics            `json:"metrics"`
	Sources   map[string]analytics.OriginMetrics `json:"sources"`
}

func (s *Server) analyticsScope(r *http.Request) (*projectRange, error) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		return nil, err
	}

	access, err := s.deps.Projects.Get(r.Context(), identity.UserID, projectID)
	if err != nil {
		return nil, err
	}

	query := r.URL.Query()
	dateRange, err := analytics.NewDateRange(query.Get("from"), query.Get("to"),
		access.Project.Location(), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return &projectRange{UserID: identity.UserID, Access: access, Range: dateRange}, nil
}

type projectRange struct {
	UserID uuid.UUID
	Access *projects.Access
	Range  analytics.DateRange
}

func (s *Server) handleAnalyticsOverview(w http.ResponseWriter, r *http.Request) {
	scope, err := s.analyticsScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	overview, err := s.deps.Analytics.Overview(r.Context(), scope.Access.Project.ID, scope.Range)
	if err != nil {
		respondError(w, r, err)
		return
	}

	respond(w, http.StatusOK, overviewResponse{
		ProjectID: scope.Access.Project.ID.String(),
		Period: periodResponse{
			From:     analytics.FormatDate(scope.Range.From),
			To:       analytics.FormatDate(scope.Range.To),
			Timezone: scope.Access.Project.Timezone,
		},
		Metrics: overview.Total,
		Sources: map[string]analytics.OriginMetrics{
			string(analytics.OriginImported): overview.Imported,
			string(analytics.OriginTracked):  overview.Tracked,
		},
	})
}

type timeseriesResponse struct {
	ProjectID   string                      `json:"project_id"`
	Period      periodResponse              `json:"period"`
	Granularity analytics.Granularity       `json:"granularity"`
	MigrationAt *time.Time                  `json:"migration_at"`
	Points      []analytics.TimeseriesPoint `json:"points"`
}

func (s *Server) handleAnalyticsTimeseries(w http.ResponseWriter, r *http.Request) {
	scope, err := s.analyticsScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	granularity, err := analytics.ParseGranularity(r.URL.Query().Get("granularity"))
	if err != nil {
		respondError(w, r, err)
		return
	}

	points, err := s.deps.Analytics.Timeseries(r.Context(), scope.Access.Project.ID, scope.Range, granularity)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var migrationAt *time.Time
	if migration, err := s.deps.Migrations.Current(r.Context(), scope.UserID, scope.Access.Project.ID); err == nil && migration != nil {
		migrationAt = migration.MigrationAt
	}

	respond(w, http.StatusOK, timeseriesResponse{
		ProjectID: scope.Access.Project.ID.String(),
		Period: periodResponse{
			From:     analytics.FormatDate(scope.Range.From),
			To:       analytics.FormatDate(scope.Range.To),
			Timezone: scope.Access.Project.Timezone,
		},
		Granularity: granularity,
		MigrationAt: migrationAt,
		Points:      points,
	})
}

type breakdownResponse struct {
	ProjectID string                   `json:"project_id"`
	Period    periodResponse           `json:"period"`
	Dimension analytics.Dimension      `json:"dimension"`
	Rows      []analytics.BreakdownRow `json:"rows"`
	Truncated bool                     `json:"truncated"`
}

func (s *Server) breakdownHandler(dimension analytics.Dimension) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, err := s.analyticsScope(r)
		if err != nil {
			respondError(w, r, err)
			return
		}

		limit, err := queryInt(r, "limit", 0)
		if err != nil {
			respondError(w, r, err)
			return
		}

		filter := analytics.BreakdownFilter{Limit: limit}
		if raw := r.URL.Query().Get("data_origin"); raw != "" {
			origin, parseErr := analytics.ParseDataOrigin(raw)
			if parseErr != nil {
				respondError(w, r, parseErr)
				return
			}
			filter.Origin = &origin
		}

		breakdown, err := s.deps.Analytics.Breakdown(r.Context(), scope.Access.Project.ID, dimension, scope.Range, filter)
		if err != nil {
			respondError(w, r, err)
			return
		}

		rows := breakdown.Rows
		if rows == nil {
			rows = []analytics.BreakdownRow{}
		}
		respondWithMeta(w, http.StatusOK, breakdownResponse{
			ProjectID: scope.Access.Project.ID.String(),
			Period: periodResponse{
				From:     analytics.FormatDate(scope.Range.From),
				To:       analytics.FormatDate(scope.Range.To),
				Timezone: scope.Access.Project.Timezone,
			},
			Dimension: breakdown.Dimension,
			Rows:      rows,
			Truncated: breakdown.Truncated,
		}, map[string]any{
			"unknown_value": "An empty value means the source could not attribute the traffic to a value of this dimension.",
		})
	}
}
