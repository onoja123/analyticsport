package exports

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
)

type Format string

const (
	FormatCSV  Format = "csv"
	FormatJSON Format = "json"
)

func ParseFormat(raw string) (Format, error) {
	switch Format(strings.ToLower(strings.TrimSpace(raw))) {
	case FormatCSV, "":
		return FormatCSV, nil
	case FormatJSON:
		return FormatJSON, nil
	default:
		return "", apperr.Validation(fmt.Sprintf("Format must be csv or json (got %q).", raw))
	}
}

func (f Format) contentType() string {
	if f == FormatJSON {
		return "application/json"
	}
	return "text/csv"
}

type Dataset string

const (
	DatasetDaily     Dataset = "daily"
	DatasetPaths     Dataset = "paths"
	DatasetCountries Dataset = "countries"
	DatasetReferrers Dataset = "referrers"
	DatasetDevices   Dataset = "devices"
	DatasetBrowsers  Dataset = "browsers"
	DatasetOS        Dataset = "os"
	DatasetEvents    Dataset = "events"
)

var datasetDimensions = map[Dataset]analytics.Dimension{
	DatasetPaths:     analytics.DimensionPath,
	DatasetCountries: analytics.DimensionCountry,
	DatasetReferrers: analytics.DimensionReferrer,
	DatasetDevices:   analytics.DimensionDevice,
	DatasetBrowsers:  analytics.DimensionBrowser,
	DatasetOS:        analytics.DimensionOS,
}

func ParseDataset(raw string) (Dataset, error) {
	dataset := Dataset(strings.ToLower(strings.TrimSpace(raw)))
	switch dataset {
	case "":
		return DatasetDaily, nil
	case DatasetDaily, DatasetEvents:
		return dataset, nil
	}
	if _, ok := datasetDimensions[dataset]; ok {
		return dataset, nil
	}
	return "", apperr.Validation(fmt.Sprintf(
		"Dataset must be one of daily, paths, countries, referrers, devices, browsers, os, events (got %q).", raw))
}

type Status string

const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
)

type Export struct {
	ID           uuid.UUID
	ProjectID    uuid.UUID
	Format       Format
	Dataset      Dataset
	DateFrom     time.Time
	DateTo       time.Time
	Metrics      []analytics.Metric
	Status       Status
	RowCount     int64
	ByteSize     int64
	ObjectKey    string
	ErrorCode    string
	ErrorMessage string
	ExpiresAt    *time.Time
	CompletedAt  *time.Time
	CreatedBy    *uuid.UUID
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (e *Export) Range() analytics.DateRange {
	return analytics.DateRange{From: e.DateFrom, To: e.DateTo}
}

func (e *Export) Filename() string {
	return fmt.Sprintf("analyticsport-%s-%s-to-%s.%s",
		e.Dataset, analytics.FormatDate(e.DateFrom), analytics.FormatDate(e.DateTo), e.Format)
}

func (e *Export) ContentType() string { return e.Format.contentType() }

const TTL = 7 * 24 * time.Hour
