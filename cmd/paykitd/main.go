package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/internal/api"
	"github.com/codercollo/paykit/internal/auth"
	"github.com/codercollo/paykit/internal/config"
	"github.com/codercollo/paykit/internal/db"
	"github.com/codercollo/paykit/internal/queue"
	"github.com/codercollo/paykit/internal/service"
	"github.com/codercollo/paykit/internal/worker"
	"github.com/codercollo/paykit/providers/mock"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	if len(os.Args) < 2 {
		logger.Error("missing subcommand", "usage", "paykitd <serve|worker>")
		os.Exit(2)
	}

	subcmd := os.Args[1]
	if subcmd != "serve" && subcmd != "worker" {
		logger.Error("unknown subcommand", "subcommand", subcmd, "usage", "paykitd <serve|worker>")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, logger, subcmd); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("paykitd exited with error", "subcommand", subcmd, "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, subcmd string) error {
	cfg, err := config.Load("app.env")
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	pool, err := pgxpool.New(ctx, cfg.DBSource)
	if err != nil {
		return fmt.Errorf("connect postgres pool: %w", err)
	}
	defer pool.Close()

	store := db.NewStore(pool)

	pspName := cfg.PSPName
	if pspName == "" {
		pspName = "mock"
	}
	pspSecret := cfg.PSPWebhookSecret
	if pspSecret == "" {
		pspSecret = "paykit_mock_webhook_secret"
	}
	psp := mock.New(pspName, pspSecret)

	// Both subcommands need Kafka: serve publishes webhooks, worker consumes them.
	// Failing here avoids passing a nil *queue.Broker inside an interface later,
	// which would defeat the handler's nil check and panic on the first webhook.
	if len(cfg.KafkaBrokers) == 0 {
		return errors.New("at least one kafka broker is required (KAFKA_BROKERS)")
	}
	broker := queue.NewBroker(queue.BrokerConfig{
		Brokers:     cfg.KafkaBrokers,
		GroupID:     "paykitd-" + subcmd,
		MaxRetries:  cfg.MaxRetry,
		BaseBackoff: cfg.RetryBaseDelay,
		MaxBackoff:  cfg.RetryMaxDelay,
	})
	defer func() {
		_ = broker.Close()
	}()

	ledgerSvc := service.NewLedgerService(pool)
	paymentSvc := service.NewPaymentService(store, ledgerSvc, psp, nil)
	payoutSvc := service.NewPayoutService(store, psp)
	idemSvc := service.NewIdempotencyService(store, cfg.IdempotencyTTL)

	tokenMaker, err := auth.NewTokenMaker([]byte(cfg.TokenSymmetricKey))
	if err != nil {
		return fmt.Errorf("init paseto token maker: %w", err)
	}

	switch subcmd {
	case "serve":
		srvCfg := api.DefaultServerConfig()
		if cfg.HTTPAddress != "" {
			srvCfg.Addr = cfg.HTTPAddress
		}
		if cfg.RateLimitRPS > 0 {
			srvCfg.RateLimitRPS = cfg.RateLimitRPS
		}
		if len(cfg.CORSAllowedOrigins) > 0 {
			srvCfg.AllowedOrigins = cfg.CORSAllowedOrigins
		}
		srvCfg.RequireAuth = true

		h := api.NewHandler(logger, store, paymentSvc, payoutSvc)
		wh := api.NewWebhookHandler(logger, store, map[string]paykit.PSP{
			pspName: psp,
		}, broker)
		srv := api.NewServer(srvCfg, logger, h, wh, tokenMaker, idemSvc)
		return srv.Run(ctx)

	case "worker":
		workerCfg := worker.DefaultConfig()
		if cfg.PSPPollAfter > 0 {
			workerCfg.PollInterval = cfg.PSPPollAfter
		}
		if cfg.PaymentStuckThreshold > 0 {
			workerCfg.StuckOrderTimeout = cfg.PaymentStuckThreshold
		}
		// paymentSvc implements worker.PaymentFinalizer via HandleWebhookOutcome.
		runner := worker.NewRunner(workerCfg, logger, store, broker, psp, paymentSvc)
		return runner.Run(ctx)

	default:
		return fmt.Errorf("unsupported subcommand %q", subcmd)
	}
}
