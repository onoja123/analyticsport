package providers

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onoja123/analyticsport/internal/apperr"
)

type ErrorKind string

const (
	KindAuthentication ErrorKind = "authentication_error"
	KindPermission     ErrorKind = "permission_error"
	KindRateLimit      ErrorKind = "rate_limit"
	KindUnavailable    ErrorKind = "provider_unavailable"
	KindInvalidData    ErrorKind = "invalid_response"
	KindUnsupported    ErrorKind = "unsupported_metric"
	KindInvalidProject ErrorKind = "invalid_project"
	KindUnknown        ErrorKind = "unknown"
)

type Error struct {
	Provider Name
	Kind     ErrorKind
	Message  string

	RetryAfter time.Duration
	cause      error
}

func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %s: %v", e.Provider, e.Kind, e.Message, e.cause)
	}
	return fmt.Sprintf("%s: %s: %s", e.Provider, e.Kind, e.Message)
}

func (e *Error) Unwrap() error { return e.cause }

func (e *Error) Retryable() bool {
	switch e.Kind {
	case KindRateLimit, KindUnavailable, KindUnknown:
		return true
	default:
		return false
	}
}

func NewError(provider Name, kind ErrorKind, message string) *Error {
	return &Error{Provider: provider, Kind: kind, Message: message}
}

func (e *Error) WithCause(err error) *Error {
	clone := *e
	clone.cause = err
	return &clone
}

func (e *Error) WithRetryAfter(d time.Duration) *Error {
	clone := *e
	clone.RetryAfter = d
	return &clone
}

var ErrUnsupported = errors.New("provider does not support this capability")

func Unsupported(provider Name, capability string) *Error {
	return (&Error{
		Provider: provider,
		Kind:     KindUnsupported,
		Message:  fmt.Sprintf("%s does not support %s.", provider, capability),
	}).WithCause(ErrUnsupported)
}

func AsAppError(err error) *apperr.Error {
	var provErr *Error
	if !errors.As(err, &provErr) {
		return apperr.From(err)
	}

	code, status := apperr.CodeInternal, http.StatusInternalServerError
	switch provErr.Kind {
	case KindAuthentication:
		code, status = apperr.CodeProviderAuthFailed, http.StatusBadGateway
	case KindPermission:
		code, status = apperr.CodeProviderPermission, http.StatusBadGateway
	case KindRateLimit:
		code, status = apperr.CodeProviderRateLimited, http.StatusTooManyRequests
	case KindUnavailable:
		code, status = apperr.CodeProviderUnavailable, http.StatusBadGateway
	case KindInvalidData:
		code, status = apperr.CodeProviderBadResponse, http.StatusBadGateway
	case KindUnsupported:
		code, status = apperr.CodeProviderUnsupported, http.StatusUnprocessableEntity
	case KindInvalidProject:
		code, status = apperr.CodeProviderInvalidTarget, http.StatusUnprocessableEntity
	}

	appErr := apperr.New(code, status, provErr.Message).
		WithCause(err).
		WithDetail("provider", string(provErr.Provider))
	if provErr.RetryAfter > 0 {
		appErr = appErr.WithDetail("retry_after_seconds", int(provErr.RetryAfter.Seconds()))
	}
	return appErr
}

func Retryable(err error) bool {
	var provErr *Error
	return errors.As(err, &provErr) && provErr.Retryable()
}

func Kind(err error) ErrorKind {
	var provErr *Error
	if errors.As(err, &provErr) {
		return provErr.Kind
	}
	return KindUnknown
}
