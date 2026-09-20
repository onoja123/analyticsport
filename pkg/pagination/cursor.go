package pagination

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	DefaultLimit = 50
	MaxLimit     = 200
)

var ErrInvalidCursor = errors.New("cursor is not valid")

type Cursor struct {
	CreatedAt time.Time `json:"created_at"`
	ID        string    `json:"id"`
}

func (c Cursor) Encode() string {
	raw, err := json.Marshal(c)
	if err != nil {

		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func Decode(encoded string) (Cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	var c Cursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	if c.ID == "" || c.CreatedAt.IsZero() {
		return Cursor{}, ErrInvalidCursor
	}
	return c, nil
}

type Params struct {
	Cursor *Cursor
	Limit  int
}

func Parse(rawCursor string, rawLimit int) (Params, error) {
	p := Params{Limit: DefaultLimit}
	switch {
	case rawLimit < 0:
		return Params{}, fmt.Errorf("limit must not be negative")
	case rawLimit > MaxLimit:
		return Params{}, fmt.Errorf("limit must not exceed %d", MaxLimit)
	case rawLimit > 0:
		p.Limit = rawLimit
	}
	if rawCursor != "" {
		c, err := Decode(rawCursor)
		if err != nil {
			return Params{}, err
		}
		p.Cursor = &c
	}
	return p, nil
}

type Page[T any] struct {
	Items      []T
	NextCursor string
	HasMore    bool
}

func Build[T any](items []T, limit int, key func(T) Cursor) Page[T] {
	page := Page[T]{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		page.HasMore = true
	}
	if page.HasMore && len(page.Items) > 0 {
		page.NextCursor = key(page.Items[len(page.Items)-1]).Encode()
	}
	return page
}
