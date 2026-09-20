package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onoja123/analyticsport/pkg/httpclient"
)

func ClassifyStatus(provider Name, status int, message string, header http.Header) error {
	if status >= 200 && status < 300 {
		return nil
	}
	if message == "" {
		message = fmt.Sprintf("%s returned HTTP %d.", provider, status)
	}

	switch status {
	case http.StatusUnauthorized:
		return NewError(provider, KindAuthentication, message)
	case http.StatusForbidden:
		return NewError(provider, KindPermission, message)
	case http.StatusNotFound:
		return NewError(provider, KindInvalidProject, message)
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return NewError(provider, KindInvalidData, message)
	case http.StatusTooManyRequests:
		retryAfter, _ := httpclient.RetryAfter(&http.Response{Header: header}, time.Now())
		return NewError(provider, KindRateLimit, fmt.Sprintf("%s rate limit reached.", provider)).
			WithRetryAfter(retryAfter)
	}
	if status >= 500 {
		return NewError(provider, KindUnavailable, message)
	}
	return NewError(provider, KindUnknown, message)
}

func RetryTransient(resp *http.Response, err error) httpclient.Decision {
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return httpclient.Stop
		}
		return httpclient.Retry
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return httpclient.Retry
	}
	return httpclient.Stop
}

func TransportError(provider Name, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return NewError(provider, KindUnavailable, fmt.Sprintf("%s could not be reached.", provider)).WithCause(err)
}
