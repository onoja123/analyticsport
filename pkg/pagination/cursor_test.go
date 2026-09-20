package pagination

import (
	"testing"
	"time"
)

func TestCursorRoundTrip(t *testing.T) {
	original := Cursor{CreatedAt: time.Date(2026, 8, 21, 10, 30, 0, 0, time.UTC), ID: "abc-123"}

	decoded, err := Decode(original.Encode())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !decoded.CreatedAt.Equal(original.CreatedAt) || decoded.ID != original.ID {
		t.Fatalf("round trip mismatch: got %+v, want %+v", decoded, original)
	}
}

func TestDecodeRejectsInvalidCursors(t *testing.T) {
	valid := Cursor{CreatedAt: time.Now().UTC(), ID: "id"}.Encode()

	tests := []struct {
		name  string
		input string
	}{
		{"empty", ""},
		{"not base64", "!!!not-base64!!!"},
		{"base64 but not json", "aGVsbG8"},
		{"missing id", Cursor{CreatedAt: time.Now().UTC()}.Encode()},
		{"missing timestamp", Cursor{ID: "id"}.Encode()},
		{"truncated", valid[:len(valid)/2]},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Decode(tc.input); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestParse(t *testing.T) {
	cursor := Cursor{CreatedAt: time.Now().UTC(), ID: "id"}.Encode()

	tests := []struct {
		name      string
		cursor    string
		limit     int
		wantLimit int
		wantErr   bool
	}{
		{name: "defaults", wantLimit: DefaultLimit},
		{name: "explicit limit", limit: 10, wantLimit: 10},
		{name: "max limit", limit: MaxLimit, wantLimit: MaxLimit},
		{name: "over max", limit: MaxLimit + 1, wantErr: true},
		{name: "negative", limit: -1, wantErr: true},
		{name: "with cursor", cursor: cursor, wantLimit: DefaultLimit},
		{name: "bad cursor", cursor: "!!!", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			params, err := Parse(tc.cursor, tc.limit)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if params.Limit != tc.wantLimit {
				t.Fatalf("limit = %d, want %d", params.Limit, tc.wantLimit)
			}
			if (params.Cursor != nil) != (tc.cursor != "") {
				t.Fatalf("cursor presence mismatch: %v", params.Cursor)
			}
		})
	}
}

func TestBuild(t *testing.T) {
	now := time.Now().UTC()
	key := func(i int) Cursor {
		return Cursor{CreatedAt: now.Add(time.Duration(i) * time.Second), ID: string(rune('a' + i))}
	}

	tests := []struct {
		name        string
		items       []int
		limit       int
		wantLen     int
		wantHasMore bool
		wantCursor  bool
	}{
		{"empty", nil, 5, 0, false, false},
		{"under limit", []int{0, 1}, 5, 2, false, false},
		{"exactly limit", []int{0, 1, 2}, 3, 3, false, false},
		{"over limit", []int{0, 1, 2, 3}, 3, 3, true, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			page := Build(tc.items, tc.limit, key)
			if len(page.Items) != tc.wantLen {
				t.Fatalf("items = %d, want %d", len(page.Items), tc.wantLen)
			}
			if page.HasMore != tc.wantHasMore {
				t.Fatalf("has_more = %v, want %v", page.HasMore, tc.wantHasMore)
			}
			if (page.NextCursor != "") != tc.wantCursor {
				t.Fatalf("next_cursor presence = %v, want %v", page.NextCursor != "", tc.wantCursor)
			}
		})
	}
}

func TestBuildCursorPointsAtLastRetainedItem(t *testing.T) {
	now := time.Now().UTC()
	items := []string{"a", "b", "c", "d"}
	key := func(s string) Cursor {
		return Cursor{CreatedAt: now, ID: s}
	}

	page := Build(items, 3, key)
	decoded, err := Decode(page.NextCursor)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.ID != "c" {
		t.Fatalf("cursor id = %q, want %q", decoded.ID, "c")
	}
}
