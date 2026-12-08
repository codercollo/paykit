package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/codercollo/paykit/internal/auth"
	"github.com/codercollo/paykit/internal/service"
	"github.com/gin-gonic/gin"
)

type ServerConfig struct {
	Addr              string
	AllowedOrigins    []string
	RateLimitRPS      float64
	RateLimitBurst    int
	RequireAuth       bool
	ReadHeaderTimeout time.Duration
	ShutdownTimeout   time.Duration
}

func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Addr:              ":8080",
		AllowedOrigins:    []string{"*"},
		RateLimitRPS:      100,
		RateLimitBurst:    200,
		RequireAuth:       false,
		ReadHeaderTimeout: 10 * time.Second,
		ShutdownTimeout:   15 * time.Second,
	}
}

type Server struct {
	cfg        ServerConfig
	logger     *slog.Logger
	router     *gin.Engine
	httpServer *http.Server
	handler    *Handler
	webhooks   *WebhookHandler
	tokenMaker *auth.TokenMaker
	idem       *service.IdempotencyService
}

func NewServer(
	cfg ServerConfig,
	logger *slog.Logger,
	handler *Handler,
	webhooks *WebhookHandler,
	tokenMaker *auth.TokenMaker,
	idem *service.IdempotencyService,
) *Server {
	if cfg.Addr == "" {
		cfg.Addr = DefaultServerConfig().Addr
	}
	if cfg.ReadHeaderTimeout <= 0 {
		cfg.ReadHeaderTimeout = DefaultServerConfig().ReadHeaderTimeout
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = DefaultServerConfig().ShutdownTimeout
	}
	if logger == nil {
		logger = slog.Default()
	}

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(RequestLogger(logger))
	router.Use(CORS(cfg.AllowedOrigins))
	router.Use(RateLimit(cfg.RateLimitRPS, cfg.RateLimitBurst))

	s := &Server{
		cfg:        cfg,
		logger:     logger,
		router:     router,
		handler:    handler,
		webhooks:   webhooks,
		tokenMaker: tokenMaker,
		idem:       idem,
	}

	s.registerRoutes(router)

	s.httpServer = &http.Server{
		Addr:              cfg.Addr,
		Handler:           router,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
	}

	return s
}

func (s *Server) Router() *gin.Engine {
	return s.router
}

func (s *Server) RegisterRoutes(engine *gin.Engine) {
	s.registerRoutes(engine)
}

func (s *Server) registerRoutes(engine *gin.Engine) {
	if s.handler != nil {
		engine.GET("/healthz", s.handler.Health)
	}

	if s.webhooks != nil {
		engine.POST("/webhooks/:psp", s.webhooks.Handle)
	}

	v1 := engine.Group("/v1")
	if s.cfg.RequireAuth && s.tokenMaker != nil {
		v1.Use(PASETOAuth(s.tokenMaker, ""))
	}

	mutating := v1.Group("")
	if s.idem != nil {
		mutating.Use(Idempotency(s.idem, ""))
	}

	if s.handler != nil {
		mutating.POST("/payments", s.handler.CreatePayment)
		v1.GET("/payments/:id", s.handler.GetPaymentOrder)
		v1.GET("/wallets/:account_id", s.handler.GetWallet)
		mutating.POST("/payouts", s.handler.CreatePayout)

		admin := v1.Group("/admin")
		if s.cfg.RequireAuth && s.tokenMaker != nil {
			admin.Use(PASETOAuth(s.tokenMaker, "admin"))
		}
		admin.POST("/reconcile", s.handler.AdminReconcileTrigger)
	}
}

func (s *Server) Run(ctx context.Context) error {
	errCh := make(chan error, 1)

	go func() {
		s.logger.Info("http server starting", "addr", s.cfg.Addr)
		if err := s.httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http listen and serve: %w", err)
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		s.logger.Info("http server shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		defer cancel()
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("http server shutdown: %w", err)
		}
		return nil
	case err := <-errCh:
		return err
	}
}
