package analytics

import (
	"fmt"

	"github.com/onoja123/analyticsport/internal/apperr"
)

type Dimension string

const (
	DimensionTotal    Dimension = "total"
	DimensionPath     Dimension = "path"
	DimensionCountry  Dimension = "country"
	DimensionReferrer Dimension = "referrer"
	DimensionDevice   Dimension = "device"
	DimensionBrowser  Dimension = "browser"
	DimensionOS       Dimension = "os"
)

type Spec struct {
	Dimension   Dimension
	Table       string
	Column      string
	EventColumn string
	Label       string
}

var specs = map[Dimension]Spec{
	DimensionPath:     {DimensionPath, "analytics_daily_paths", "path", "path", "path"},
	DimensionCountry:  {DimensionCountry, "analytics_daily_countries", "country", "country", "country"},
	DimensionReferrer: {DimensionReferrer, "analytics_daily_referrers", "referrer", "referrer_host", "referrer"},
	DimensionDevice:   {DimensionDevice, "analytics_daily_devices", "device", "device_type", "device"},
	DimensionBrowser:  {DimensionBrowser, "analytics_daily_browsers", "browser", "browser", "browser"},
	DimensionOS:       {DimensionOS, "analytics_daily_os", "os", "os", "os"},
}

func BreakdownDimensions() []Dimension {
	return []Dimension{DimensionPath, DimensionCountry, DimensionReferrer, DimensionDevice, DimensionBrowser, DimensionOS}
}

func LookupSpec(d Dimension) (Spec, error) {
	spec, ok := specs[d]
	if !ok {
		return Spec{}, apperr.Validation(fmt.Sprintf("Dimension %q is not supported.", d))
	}
	return spec, nil
}

func ParseDimension(raw string) (Dimension, error) {
	d := Dimension(raw)
	if d == DimensionTotal {
		return d, nil
	}
	if _, ok := specs[d]; ok {
		return d, nil
	}
	return "", apperr.Validation(fmt.Sprintf(
		"Dimension must be one of total, path, country, referrer, device, browser, os (got %q).", raw))
}

func ParseDimensions(raw []string) ([]Dimension, error) {
	seen := make(map[Dimension]struct{}, len(raw))
	out := make([]Dimension, 0, len(raw))
	for _, item := range raw {
		d, err := ParseDimension(item)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[d]; dup {
			return nil, apperr.Validation(fmt.Sprintf("Dimension %q is listed more than once.", item))
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	return out, nil
}
