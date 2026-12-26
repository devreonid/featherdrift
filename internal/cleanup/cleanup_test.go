package cleanup

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunnerRunOnceAndResilience(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runner := &Runner{
		MessageRetention:        30 * 24 * time.Hour,
		RevokedSessionRetention: 7 * 24 * time.Hour,
		Logger:                  logger,
		PruneSessions: func(_ context.Context, _ time.Duration) (int64, error) {
			return 0, errors.New("db hiccup")
		},
		PruneNebula: func(_ context.Context, _ time.Duration) (int64, int64, error) {
			return 3, 2, nil
		},
		PruneSkynestMessages: func(_ context.Context, _ time.Duration) (int64, error) {
			return 4, nil
		},
	}

	stats := runner.RunOnce(context.Background())
	if stats.SessionsDeleted != 0 || stats.NebulaMessagesDeleted != 3 || stats.NebulaInvitesDeleted != 2 || stats.SkynestMessagesDeleted != 4 {
		t.Fatalf("unexpected cleanup stats: %+v", stats)
	}
}

func TestRunnerStartStopsOnCancel(t *testing.T) {
	var runs atomic.Int32
	runner := &Runner{
		Interval: 10 * time.Millisecond,
		PruneSessions: func(_ context.Context, _ time.Duration) (int64, error) {
			runs.Add(1)
			return 1, nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	runner.Start(ctx)
	time.Sleep(35 * time.Millisecond)
	cancel()
	afterCancel := runs.Load()
	if afterCancel == 0 {
		t.Fatalf("expected ticker to run at least once")
	}
	time.Sleep(25 * time.Millisecond)
	if runs.Load() > afterCancel+1 {
		t.Fatalf("expected runner to stop after cancel")
	}
}
