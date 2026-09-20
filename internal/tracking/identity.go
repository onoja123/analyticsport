package tracking

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/pkg/crypto"
	"github.com/onoja123/analyticsport/pkg/logger"
)

const visitorIDLength = 32

type Resolver struct {
	redis          *redis.Client
	sessionTimeout time.Duration
}

func NewResolver(client *redis.Client, sessionTimeout time.Duration) *Resolver {
	return &Resolver{redis: client, sessionTimeout: sessionTimeout}
}

type Identity struct {
	VisitorID string
	SessionID string

	NewSession bool
}

func (r *Resolver) Resolve(ctx context.Context, project *projects.Project, client ClientContext, localDate time.Time, clientVisitorID, clientSessionID string) Identity {
	visitorID := r.visitorID(project, client, localDate, clientVisitorID)
	sessionID, isNew := r.sessionID(ctx, project.ID, visitorID, clientSessionID, project.TrackingMode)
	return Identity{VisitorID: visitorID, SessionID: sessionID, NewSession: isNew}
}

func (r *Resolver) visitorID(project *projects.Project, client ClientContext, localDate time.Time, clientVisitorID string) string {
	if project.TrackingMode == projects.TrackingModeCookie && clientVisitorID != "" {
		return clientVisitorID
	}
	return crypto.HashHex(
		project.TrackingSalt(),
		project.ID.String(),
		localDate.Format("2006-01-02"),
		client.IP,
		client.UserAgent,
	)[:visitorIDLength]
}

func sessionKey(projectID uuid.UUID, visitorID string) string {
	return "ap:session:" + projectID.String() + ":" + visitorID
}

func (r *Resolver) sessionID(ctx context.Context, projectID uuid.UUID, visitorID, clientSessionID string, mode projects.TrackingMode) (string, bool) {
	if mode == projects.TrackingModeCookie && clientSessionID != "" {

		if r.redis != nil {
			_ = r.redis.Set(ctx, sessionKey(projectID, visitorID), clientSessionID, r.sessionTimeout).Err()
		}
		return clientSessionID, false
	}

	key := sessionKey(projectID, visitorID)
	if r.redis != nil {
		existing, err := r.redis.GetEx(ctx, key, r.sessionTimeout).Result()
		switch {
		case err == nil && existing != "":
			return existing, false
		case err != nil && !errors.Is(err, redis.Nil):

			logger.From(ctx).WarnContext(ctx, "session lookup failed, deriving session id",
				slog.String("error", err.Error()))
			return r.derivedSessionID(visitorID), false
		}

		sessionID := uuid.NewString()
		if err := r.redis.Set(ctx, key, sessionID, r.sessionTimeout).Err(); err != nil {
			logger.From(ctx).WarnContext(ctx, "session store failed, deriving session id",
				slog.String("error", err.Error()))
			return r.derivedSessionID(visitorID), false
		}
		return sessionID, true
	}
	return r.derivedSessionID(visitorID), false
}

func (r *Resolver) derivedSessionID(visitorID string) string {
	bucket := time.Now().UTC().Unix() / int64(r.sessionTimeout.Seconds())
	return crypto.HashHex("session", visitorID, strconv.FormatInt(bucket, 10))[:visitorIDLength]
}
