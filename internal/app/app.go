package app

import (
	"context"
	"log"
	"os/signal"
	"syscall"
	"time"

	"github.com/pb-kecebong/backend/internal/config"
	"github.com/pb-kecebong/backend/internal/database"
	"github.com/pb-kecebong/backend/internal/httpapi"
	"github.com/pb-kecebong/backend/internal/modules/auth"
	"github.com/pb-kecebong/backend/internal/modules/dashboard"
	financemod "github.com/pb-kecebong/backend/internal/modules/finance"
	"github.com/pb-kecebong/backend/internal/modules/inventory"
	"github.com/pb-kecebong/backend/internal/modules/mabar"
	"github.com/pb-kecebong/backend/internal/modules/matchmaker"
	"github.com/pb-kecebong/backend/internal/modules/openplay"
	"github.com/pb-kecebong/backend/internal/modules/period"
	"github.com/pb-kecebong/backend/internal/modules/player"
	"github.com/pb-kecebong/backend/internal/modules/report"
	"github.com/pb-kecebong/backend/internal/modules/venue"
	"github.com/pb-kecebong/backend/internal/notify"
	"github.com/pb-kecebong/backend/internal/storage"
)

// Run builds the application and owns its external resource lifecycle.
func Run(cfg config.Config) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := database.Connect(ctx, cfg.DatabaseConnectionString())
	if err != nil {
		log.Fatalf("database connection failed: %v", err)
	}
	defer pool.Close()

	// A rotating/default JWT_SECRET invalidates every stored session on each
	// deploy (frontend then sees 401 UNAUTHORIZED). Keep one persistent
	// secret in production instead of regenerating it per release.
	if cfg.JWTSecret == "" || cfg.JWTSecret == "dev-only-secret" || cfg.JWTSecret == "change-me-in-production" {
		log.Printf("WARNING: JWT_SECRET is insecure/default; sessions will not survive redeploys. Set a persistent JWT_SECRET in production.")
	}

	if err := database.Migrate(ctx, pool); err != nil {
		log.Fatalf("migration failed: %v", err)
	}

	authSvc := auth.NewService(pool, cfg.JWTSecret)
	if err := authSvc.EnsureAdminUser(ctx); err != nil {
		log.Fatalf("admin setup: %v", err)
	}

	storageSvc := storage.New(cfg)
	tgNotifier := notify.NewTelegram(cfg)
	if tgNotifier.Enabled() {
		log.Printf("telegram notifier enabled")
	}
	periodSvc := period.NewServiceWithNotifier(pool, storageSvc, tgNotifier, cfg.PublicAppURL)

	// Background ticker for expiring stale unsubmitted WAITING_PAYMENT payments.
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n, err := periodSvc.ExpireStalePayments(ctx); err == nil && n > 0 {
					log.Printf("expired %d stale membership payment(s)", n)
				}
			}
		}
	}()

	app := httpapi.NewRouter(httpapi.Dependencies{
		Auth:       authSvc,
		Dashboard:  dashboard.NewService(pool),
		Finance:    financemod.NewService(pool),
		Inventory:  inventory.NewService(pool),
		Mabar:      mabar.NewServiceWithNotifier(pool, tgNotifier, cfg.PublicAppURL),
		MatchMaker: matchmaker.NewService(pool, cfg),
		OpenPlay:   openplay.NewService(pool),
		Period:     periodSvc,
		Player:     player.NewService(pool),
		Report:     report.NewService(pool),
		Venue:      venue.NewService(pool),
	}, cfg)

	go func() {
		log.Printf("pb-kecebong backend listening on :%s", cfg.Port)
		if err := app.Listen(":" + cfg.Port); err != nil {
			log.Fatalf("server failed: %v", err)
		}
	}()

	<-ctx.Done()
	_ = app.ShutdownWithTimeout(10 * time.Second)
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer flushCancel()
	tgNotifier.Close(flushCtx)
}
