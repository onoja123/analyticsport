package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"strconv"
	"time"
)

type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
}

func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{MaxAttempts: 5, BaseDelay: 5 * time.Second, MaxDelay: 10 * time.Minute}
}

type Decision int

const (
	Stop Decision = iota

	Retry
)

type Classifier func(resp *http.Response, err error) Decision

type Client struct {
	http           *http.Client
	policy         RetryPolicy
	maxBodyBytes   int64
	sleep          func(context.Context, time.Duration) error
	jitterFraction float64
}

type Option func(*Client)

func WithHTTPClient(c *http.Client) Option {
	return func(cl *Client) { cl.http = c }
}

func WithRetryPolicy(p RetryPolicy) Option {
	return func(cl *Client) { cl.policy = p }
}

func WithMaxBodyBytes(n int64) Option {
	return func(cl *Client) { cl.maxBodyBytes = n }
}

func WithSleeper(fn func(context.Context, time.Duration) error) Option {
	return func(cl *Client) { cl.sleep = fn }
}

const (
	defaultTimeout      = 30 * time.Second
	defaultMaxBodyBytes = 32 << 20
	defaultJitter       = 0.2
)

func New(opts ...Option) *Client {
	c := &Client{
		http:           &http.Client{Timeout: defaultTimeout},
		policy:         DefaultRetryPolicy(),
		maxBodyBytes:   defaultMaxBodyBytes,
		sleep:          sleepCtx,
		jitterFraction: defaultJitter,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	Attempts   int
}

var ErrTooManyAttempts = errors.New("request failed after the maximum number of attempts")

func (c *Client) Do(ctx context.Context, newRequest func(context.Context) (*http.Request, error), classify Classifier) (*Response, error) {
	var lastErr error

	for attempt := 1; attempt <= c.policy.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		req, err := newRequest(ctx)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}

		resp, err := c.http.Do(req)
		decision := classify(resp, err)

		if err != nil {
			lastErr = err
			if decision == Stop {
				return nil, err
			}
		} else {
			body, readErr := c.readBody(resp)
			if readErr != nil {
				return nil, readErr
			}

			result := &Response{StatusCode: resp.StatusCode, Header: resp.Header, Body: body, Attempts: attempt}
			if decision == Stop || attempt == c.policy.MaxAttempts {
				return result, nil
			}
			lastErr = fmt.Errorf("provider returned retryable status %d", resp.StatusCode)
		}

		if attempt == c.policy.MaxAttempts {
			break
		}
		if err := c.sleep(ctx, c.backoff(attempt, resp)); err != nil {
			return nil, err
		}
	}

	if lastErr == nil {
		lastErr = ErrTooManyAttempts
	}
	return nil, fmt.Errorf("%w: %v", ErrTooManyAttempts, lastErr)
}

func (c *Client) readBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}
	if int64(len(body)) > c.maxBodyBytes {
		return nil, fmt.Errorf("response body exceeds %d bytes", c.maxBodyBytes)
	}
	return body, nil
}

func (c *Client) backoff(attempt int, resp *http.Response) time.Duration {
	if d, ok := RetryAfter(resp, time.Now()); ok {
		return min(d, c.policy.MaxDelay)
	}
	exp := float64(c.policy.BaseDelay) * math.Pow(2, float64(attempt-1))
	delay := time.Duration(math.Min(exp, float64(c.policy.MaxDelay)))
	jitter := time.Duration(rand.Float64() * c.jitterFraction * float64(delay))
	return delay - time.Duration(c.jitterFraction*float64(delay)/2) + jitter
}

func RetryAfter(resp *http.Response, now time.Time) (time.Duration, bool) {
	if resp == nil {
		return 0, false
	}
	if v := resp.Header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
			return time.Duration(secs) * time.Second, true
		}
		if when, err := http.ParseTime(v); err == nil {
			if d := when.Sub(now); d > 0 {
				return d, true
			}
			return 0, true
		}
	}
	for _, key := range []string{"X-RateLimit-Reset", "x-ratelimit-reset"} {
		if v := resp.Header.Get(key); v != "" {
			if unix, err := strconv.ParseInt(v, 10, 64); err == nil {
				if d := time.Unix(unix, 0).Sub(now); d > 0 {
					return d, true
				}
				return 0, true
			}
		}
	}
	return 0, false
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
