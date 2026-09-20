package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/pkg/logger"
	"github.com/onoja123/analyticsport/pkg/pagination"
)

type envelope struct {
	Data any            `json:"data"`
	Meta map[string]any `json:"meta,omitempty"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    apperr.Code    `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if payload == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(payload); err != nil {

		slog.Default().Error("write response body", slog.String("error", err.Error()))
	}
}

func respond(w http.ResponseWriter, status int, data any) {
	writeJSON(w, status, envelope{Data: data})
}

func respondWithMeta(w http.ResponseWriter, status int, data any, meta map[string]any) {
	writeJSON(w, status, envelope{Data: data, Meta: meta})
}

func respondPage[T any, R any](w http.ResponseWriter, page pagination.Page[T], render func(T) R) {
	items := make([]R, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, render(item))
	}
	respondWithMeta(w, http.StatusOK, items, map[string]any{
		"pagination": map[string]any{
			"next_cursor": page.NextCursor,
			"has_more":    page.HasMore,
		},
	})
}

func respondError(w http.ResponseWriter, r *http.Request, err error) {
	appErr := apperr.From(err)
	ctx := r.Context()

	if appErr.Status >= http.StatusInternalServerError {
		logger.From(ctx).ErrorContext(ctx, "request failed",
			slog.String("error", err.Error()),
			slog.String("code", string(appErr.Code)))
	} else {
		logger.From(ctx).DebugContext(ctx, "request rejected",
			slog.String("error", appErr.Message),
			slog.String("code", string(appErr.Code)))
	}

	writeJSON(w, appErr.Status, errorEnvelope{Error: errorBody{
		Code:    appErr.Code,
		Message: appErr.Message,
		Details: appErr.Details,
	}})
}

func decodeJSON(r *http.Request, dst any) error {
	contentType := r.Header.Get("Content-Type")
	if contentType != "" {
		mediaType, _, _ := strings.Cut(contentType, ";")
		if strings.TrimSpace(mediaType) != "application/json" {
			return apperr.New(apperr.CodeUnsupportedMedia, http.StatusUnsupportedMediaType,
				"The request body must be application/json.")
		}
	}

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		switch {
		case errors.Is(err, io.EOF):
			return apperr.Invalid("A JSON request body is required.")
		case errors.As(err, &maxBytesErr):
			return apperr.New(apperr.CodePayloadTooLarge, http.StatusRequestEntityTooLarge,
				fmt.Sprintf("The request body exceeds %d bytes.", maxBytesErr.Limit))
		}

		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) {
			return apperr.Invalid(fmt.Sprintf("The request body is not valid JSON (offset %d).", syntaxErr.Offset))
		}
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return apperr.Invalid(fmt.Sprintf("Field %q must be a %s.", typeErr.Field, typeErr.Type))
		}
		return apperr.Invalid("The request body could not be decoded.").WithCause(err)
	}

	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return apperr.Invalid("The request body must contain a single JSON object.")
	}
	return nil
}

func pathUUID(r *http.Request, name string) (uuid.UUID, error) {
	raw := chiURLParam(r, name)
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, apperr.Invalid(fmt.Sprintf("%s must be a UUID.", name))
	}
	return id, nil
}

func queryInt(r *http.Request, name string, fallback int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, apperr.Invalid(fmt.Sprintf("%s must be an integer.", name))
	}
	return value, nil
}

func queryBool(r *http.Request, name string) (*bool, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return nil, apperr.Invalid(fmt.Sprintf("%s must be true or false.", name))
	}
	return &value, nil
}

func paginationParams(r *http.Request) (pagination.Params, error) {
	limit, err := queryInt(r, "limit", 0)
	if err != nil {
		return pagination.Params{}, err
	}
	params, err := pagination.Parse(r.URL.Query().Get("cursor"), limit)
	if err != nil {
		return pagination.Params{}, apperr.Invalid(err.Error())
	}
	return params, nil
}

func apperrInvalidUUID(field string) error {
	return apperr.Invalid(fmt.Sprintf("%s must be a UUID.", field))
}
