package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type Result struct {
	Allowed    bool
	Limit      int
	Remaining  int
	RetryAfter time.Duration
	ResetAt    time.Time
}

type Limiter struct {
	redis  *redis.Client
	prefix string

	failOpen bool
}

func New(client *redis.Client, prefix string, failOpen bool) *Limiter {
	return &Limiter{redis: client, prefix: prefix, failOpen: failOpen}
}

var ErrUnavailable = errors.New("rate limiter backend is unavailable")

func (l *Limiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (Result, error) {
	if limit <= 0 {
		return Result{Allowed: false, Limit: limit}, nil
	}

	now := time.Now()
	bucket := now.UnixNano() / int64(window)
	redisKey := fmt.Sprintf("%s:%s:%d", l.prefix, key, bucket)
	resetAt := time.Unix(0, (bucket+1)*int64(window))

	pipe := l.redis.TxPipeline()
	count := pipe.Incr(ctx, redisKey)
	pipe.Expire(ctx, redisKey, window)
	if _, err := pipe.Exec(ctx); err != nil {
		if l.failOpen {
			return Result{Allowed: true, Limit: limit, Remaining: limit, ResetAt: resetAt}, nil
		}
		return Result{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	used := int(count.Val())
	result := Result{
		Limit:     limit,
		Remaining: max(limit-used, 0),
		ResetAt:   resetAt,
		Allowed:   used <= limit,
	}
	if !result.Allowed {
		result.RetryAfter = time.Until(resetAt)
		if result.RetryAfter < 0 {
			result.RetryAfter = 0
		}
	}
	return result, nil
}
