package cleanup

import (
	"context"
	"log/slog"
	"time"
)

// Stats reports how many rows each pruner deleted during a cleanup pass.
type Stats struct {
	SessionsDeleted        int64
	NebulaMessagesDeleted  int64
	NebulaInvitesDeleted   int64
	SkynestMessagesDeleted int64
}

// Runner periodically prunes expired sessions, invites, and old messages.
type Runner struct {
	Interval                time.Duration
	MessageRetention        time.Duration
	RevokedSessionRetention time.Duration
	Logger                  *slog.Logger
	PruneSessions           func(ctx context.Context, revokedRetention time.Duration) (int64, error)
	PruneNebula             func(ctx context.Context, retention time.Duration) (messagesDeleted int64, invitesDeleted int64, err error)
	PruneSkynestMessages    func(ctx context.Context, maxAge time.Duration) (int64, error)
}

// RunOnce executes one full cleanup pass across all configured pruners.
func (r *Runner) RunOnce(ctx context.Context) Stats {
	var stats Stats
	revokedRetention := r.RevokedSessionRetention
	if revokedRetention <= 0 {
		revokedRetention = 7 * 24 * time.Hour
	}
	msgRetention := r.MessageRetention
	if msgRetention <= 0 {
		msgRetention = 30 * 24 * time.Hour
	}

	if r.PruneSessions != nil {
		n, err := r.PruneSessions(ctx, revokedRetention)
		if err != nil {
			r.logWarn("cleanup_sessions_failed", err)
		} else {
			stats.SessionsDeleted = n
		}
	}

	if r.PruneNebula != nil {
		msgs, invs, err := r.PruneNebula(ctx, msgRetention)
		if err != nil {
			r.logWarn("cleanup_nebula_failed", err)
		} else {
			stats.NebulaMessagesDeleted = msgs
			stats.NebulaInvitesDeleted = invs
		}
	}

	if r.PruneSkynestMessages != nil {
		n, err := r.PruneSkynestMessages(ctx, msgRetention)
		if err != nil {
			r.logWarn("cleanup_skynest_messages_failed", err)
		} else {
			stats.SkynestMessagesDeleted = n
		}
	}

	if r.Logger != nil {
		total := stats.SessionsDeleted + stats.NebulaMessagesDeleted + stats.NebulaInvitesDeleted + stats.SkynestMessagesDeleted
		if total > 0 {
			r.Logger.Info("db_cleanup_completed",
				slog.Int64("sessions", stats.SessionsDeleted),
				slog.Int64("nebula_messages", stats.NebulaMessagesDeleted),
				slog.Int64("nebula_invites", stats.NebulaInvitesDeleted),
				slog.Int64("skynest_messages", stats.SkynestMessagesDeleted),
			)
		} else {
			r.Logger.Debug("db_cleanup_completed", slog.Int64("total_deleted", 0))
		}
	}

	return stats
}

// Start launches the background cleanup ticker until ctx is cancelled.
func (r *Runner) Start(ctx context.Context) {
	if r.Interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(r.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				passCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				r.RunOnce(passCtx)
				cancel()
			}
		}
	}()
}

func (r *Runner) logWarn(msg string, err error) {
	if r.Logger != nil {
		r.Logger.Warn(msg, slog.String("error", err.Error()))
	}
}
