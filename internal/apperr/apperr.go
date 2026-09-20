package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

type Code string

const (
	CodeInvalidRequest   Code = "invalid_request"
	CodeValidationFailed Code = "validation_failed"
	CodeUnauthorized     Code = "unauthorized"
	CodeForbidden        Code = "forbidden"
	CodeNotFound         Code = "not_found"
	CodeConflict         Code = "conflict"
	CodePayloadTooLarge  Code = "payload_too_large"
	CodeUnsupportedMedia Code = "unsupported_media_type"
	CodeRateLimited      Code = "rate_limited"
	CodeInternal         Code = "internal_error"
	CodeUnavailable      Code = "service_unavailable"

	CodeEmailTaken            Code = "email_already_registered"
	CodeInvalidCredentials    Code = "invalid_credentials"
	CodeSessionExpired        Code = "session_expired"
	CodeSlugTaken             Code = "slug_already_taken"
	CodeDomainTaken           Code = "domain_already_registered"
	CodeInvalidDomain         Code = "invalid_domain"
	CodeUnknownProvider       Code = "unknown_provider"
	CodeProviderNotConnected  Code = "provider_not_connected"
	CodeProviderUnsupported   Code = "provider_capability_unsupported"
	CodeProviderAuthFailed    Code = "provider_authentication_failed"
	CodeProviderPermission    Code = "provider_permission_denied"
	CodeProviderRateLimited   Code = "provider_rate_limited"
	CodeProviderUnavailable   Code = "provider_unavailable"
	CodeProviderBadResponse   Code = "provider_invalid_response"
	CodeProviderInvalidTarget Code = "provider_invalid_project"
	CodeCredentialsExpired    Code = "provider_credentials_expired"
	CodeImportInProgress      Code = "import_already_in_progress"
	CodeImportNotCancellable  Code = "import_not_cancellable"
	CodeInvalidCSV            Code = "invalid_csv"
	CodeUnsupportedMetric     Code = "unsupported_metric"
	CodeExportNotReady        Code = "export_not_ready"
	CodeStorageUnavailable    Code = "storage_unavailable"
	CodeMigrationActive       Code = "migration_already_active"
	CodeTrackingNotVerified   Code = "tracking_not_verified"
)

type Error struct {
	Code    Code
	Status  int
	Message string
	Details map[string]any
	cause   error
}

func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.cause }

func (e *Error) WithCause(err error) *Error {
	clone := *e
	clone.cause = err
	return &clone
}

func (e *Error) WithDetail(key string, value any) *Error {
	clone := *e
	clone.Details = make(map[string]any, len(e.Details)+1)
	for k, v := range e.Details {
		clone.Details[k] = v
	}
	clone.Details[key] = value
	return &clone
}

func New(code Code, status int, message string) *Error {
	return &Error{Code: code, Status: status, Message: message}
}

func Invalid(message string) *Error {
	return New(CodeInvalidRequest, http.StatusBadRequest, message)
}

func Validation(message string) *Error {
	return New(CodeValidationFailed, http.StatusUnprocessableEntity, message)
}

func Unauthorized(message string) *Error {
	return New(CodeUnauthorized, http.StatusUnauthorized, message)
}

func Forbidden(message string) *Error {
	return New(CodeForbidden, http.StatusForbidden, message)
}

func NotFound(resource string) *Error {
	return New(CodeNotFound, http.StatusNotFound, resource+" was not found")
}

func Conflict(code Code, message string) *Error {
	return New(code, http.StatusConflict, message)
}

func Internal(cause error) *Error {
	return (&Error{
		Code:    CodeInternal,
		Status:  http.StatusInternalServerError,
		Message: "An unexpected error occurred.",
	}).WithCause(cause)
}

func From(err error) *Error {
	if err == nil {
		return nil
	}
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr
	}
	return Internal(err)
}

func Is(err error, code Code) bool {
	var appErr *Error
	return errors.As(err, &appErr) && appErr.Code == code
}
