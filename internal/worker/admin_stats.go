package worker

import (
	"context"
	"fmt"

	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// AdminStatsJob periodically fetches system stats and broadcasts to connected admin WebSocket clients.
func AdminStatsJob(analyticsRepo *postgres.AnalyticsRepo, hub *realtime.AdminHub) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		// Only broadcast if there are connected clients
		if hub.ClientCount() == 0 {
			return nil
		}

		stats, err := analyticsRepo.GetSystemStats(ctx)
		if err != nil {
			// The manager logs it (at warning level when the query ran out
			// of time) and the next tick tries again.
			return fmt.Errorf("admin stats broadcast: %w", err)
		}

		hub.Broadcast(map[string]any{
			"type": "admin.stats",
			"data": stats,
		})

		return nil
	}
}
