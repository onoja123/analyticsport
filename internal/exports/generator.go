package exports

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/storage"
	"github.com/onoja123/analyticsport/pkg/logger"
)

type Generator struct {
	store    *Store
	files    *FileStore
	queries  *analytics.QueryService
	events   *analytics.EventStore
	projects *projects.Store
	storage  *storage.Client
	audit    *audit.Logger
}

func NewGenerator(
	store *Store,
	files *FileStore,
	queries *analytics.QueryService,
	events *analytics.EventStore,
	projectStore *projects.Store,
	objectStorage *storage.Client,
	auditLog *audit.Logger,
) *Generator {
	return &Generator{
		store:    store,
		files:    files,
		queries:  queries,
		events:   events,
		projects: projectStore,
		storage:  objectStorage,
		audit:    auditLog,
	}
}

const eventExportBatch = 5000

func (g *Generator) Run(ctx context.Context, exportID uuid.UUID) error {
	export, err := g.store.Claim(ctx, exportID)
	if err != nil {
		return err
	}
	if export == nil {
		logger.From(ctx).InfoContext(ctx, "export not claimable, skipping",
			slog.String("export_id", exportID.String()))
		return nil
	}

	ctx = logger.WithField(ctx, logger.FieldProjectID, export.ProjectID.String())

	content, rows, err := g.render(ctx, export)
	if err != nil {
		appErr := apperr.From(err)
		if failErr := g.store.Fail(ctx, export.ID, string(appErr.Code), appErr.Message); failErr != nil {
			return failErr
		}
		logger.From(ctx).ErrorContext(ctx, "export failed", slog.String("error", err.Error()))
		return nil
	}

	objectKey, err := g.persist(ctx, export, content)
	if err != nil {

		return err
	}

	expiresAt := time.Now().UTC().Add(TTL)
	if err := g.store.Complete(ctx, export.ID, rows, int64(len(content)), objectKey, expiresAt); err != nil {
		return err
	}

	if project, err := g.projects.ByID(ctx, export.ProjectID); err == nil {
		g.audit.Record(ctx, audit.Record{
			OrganizationID: &project.OrganizationID,
			UserID:         export.CreatedBy,
			Action:         audit.ActionExportCompleted,
			ResourceType:   "export",
			ResourceID:     &export.ID,
			Metadata:       map[string]any{"rows": rows, "bytes": len(content), "dataset": string(export.Dataset)},
		})
	}

	logger.From(ctx).InfoContext(ctx, "export completed",
		slog.Int64("rows", rows), slog.Int("bytes", len(content)))
	return nil
}

func (g *Generator) persist(ctx context.Context, export *Export, content []byte) (string, error) {
	if g.storage.Enabled() {
		key := fmt.Sprintf("exports/%s/%s.%s", export.ProjectID, export.ID, export.Format)
		if err := g.storage.Put(ctx, key, content, export.ContentType()); err != nil {
			return "", err
		}
		return key, nil
	}
	if err := g.files.Put(ctx, export.ID, export.Filename(), export.ContentType(), content); err != nil {
		return "", err
	}
	return "", nil
}

func (g *Generator) render(ctx context.Context, export *Export) ([]byte, int64, error) {
	switch {
	case export.Dataset == DatasetDaily:
		return g.renderDaily(ctx, export)
	case export.Dataset == DatasetEvents:
		return g.renderEvents(ctx, export)
	default:
		dimension, ok := datasetDimensions[export.Dataset]
		if !ok {
			return nil, 0, apperr.Validation(fmt.Sprintf("Dataset %q cannot be exported.", export.Dataset))
		}
		return g.renderDimension(ctx, export, dimension)
	}
}

func (g *Generator) renderDaily(ctx context.Context, export *Export) ([]byte, int64, error) {
	rows, err := g.queries.Daily(ctx, export.ProjectID, export.Range())
	if err != nil {
		return nil, 0, err
	}

	header := []string{"date", "data_origin"}
	numeric := make([]string, 0, len(export.Metrics))
	for _, metric := range export.Metrics {
		header = append(header, string(metric))
		numeric = append(numeric, string(metric))
	}
	header = append(header, "quality")

	writer := newRowWriter(export.Format, header, numeric...)
	for _, row := range rows {
		record := []string{analytics.FormatDate(row.Date), string(row.Origin)}
		for _, metric := range export.Metrics {
			record = append(record, strconv.FormatInt(metricValue(row, metric), 10))
		}
		record = append(record, string(row.Quality))
		if err := writer.write(record); err != nil {
			return nil, 0, err
		}
	}
	return writer.finish()
}

func metricValue(row analytics.DailyRow, metric analytics.Metric) int64 {
	switch metric {
	case analytics.MetricUniqueVisitors:
		return row.UniqueVisitors
	case analytics.MetricSessions:
		return row.Sessions
	default:
		return row.PageViews
	}
}

func (g *Generator) renderDimension(ctx context.Context, export *Export, dimension analytics.Dimension) ([]byte, int64, error) {
	rows, err := g.queries.DimensionRows(ctx, export.ProjectID, dimension, export.Range())
	if err != nil {
		return nil, 0, err
	}

	spec, err := analytics.LookupSpec(dimension)
	if err != nil {
		return nil, 0, err
	}

	writer := newRowWriter(export.Format,
		[]string{"date", "data_origin", spec.Label, "page_views", "unique_visitors", "quality"},
		"page_views", "unique_visitors")
	for _, row := range rows {
		if err := writer.write([]string{
			analytics.FormatDate(row.Date),
			string(row.Origin),
			row.Value,
			strconv.FormatInt(row.PageViews, 10),
			strconv.FormatInt(row.UniqueVisitors, 10),
			string(row.Quality),
		}); err != nil {
			return nil, 0, err
		}
	}
	return writer.finish()
}

func (g *Generator) renderEvents(ctx context.Context, export *Export) ([]byte, int64, error) {
	writer := newRowWriter(export.Format, []string{
		"timestamp", "date", "event_type", "event_name", "path", "referrer", "referrer_host",
		"country", "device", "browser", "os", "session_id", "visitor_id", "data_origin", "source_provider",
	})

	err := g.events.StreamEvents(ctx, export.ProjectID, export.Range(), eventExportBatch,
		func(row analytics.ExportRow) error {
			return writer.write([]string{
				row.Timestamp.UTC().Format(time.RFC3339),
				analytics.FormatDate(row.LocalDate),
				row.EventType, row.EventName, row.Path, row.Referrer, row.ReferrerHost,
				row.Country, row.DeviceType, row.Browser, row.OS,
				row.SessionID, row.VisitorID, row.Origin, row.Provider,
			})
		})
	if err != nil {
		return nil, 0, err
	}
	return writer.finish()
}

type rowWriter struct {
	format  Format
	header  []string
	numeric map[string]struct{}
	buf     bytes.Buffer
	csv     *csv.Writer
	json    []map[string]any
	rows    int64
	err     error
}

func newRowWriter(format Format, header []string, numericColumns ...string) *rowWriter {
	w := &rowWriter{format: format, header: header, numeric: make(map[string]struct{}, len(numericColumns))}
	for _, name := range numericColumns {
		w.numeric[name] = struct{}{}
	}
	if format == FormatCSV {
		w.csv = csv.NewWriter(&w.buf)
		w.err = w.csv.Write(header)
	}
	return w
}

func (w *rowWriter) write(record []string) error {
	if w.err != nil {
		return w.err
	}
	w.rows++

	if w.format == FormatCSV {
		w.err = w.csv.Write(record)
		return w.err
	}

	entry := make(map[string]any, len(w.header))
	for i, name := range w.header {
		if i >= len(record) {
			continue
		}
		if _, isNumeric := w.numeric[name]; isNumeric {
			value, err := strconv.ParseInt(record[i], 10, 64)
			if err != nil {
				w.err = fmt.Errorf("column %s is not numeric: %w", name, err)
				return w.err
			}
			entry[name] = value
			continue
		}
		entry[name] = record[i]
	}
	w.json = append(w.json, entry)
	return nil
}

func (w *rowWriter) finish() ([]byte, int64, error) {
	if w.err != nil {
		return nil, 0, fmt.Errorf("write export row: %w", w.err)
	}

	if w.format == FormatCSV {
		w.csv.Flush()
		if err := w.csv.Error(); err != nil {
			return nil, 0, fmt.Errorf("flush export: %w", err)
		}
		return w.buf.Bytes(), w.rows, nil
	}

	if w.json == nil {
		w.json = []map[string]any{}
	}
	encoded, err := json.Marshal(w.json)
	if err != nil {
		return nil, 0, fmt.Errorf("encode export: %w", err)
	}
	return encoded, w.rows, nil
}
