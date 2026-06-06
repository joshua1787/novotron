package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"novotron/backend/internal/alerts"
	"novotron/backend/internal/auth"
	"novotron/backend/internal/billing"
	"novotron/backend/internal/catalog"
	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
	"novotron/backend/internal/digest"
	"novotron/backend/internal/dpdp"
	"novotron/backend/internal/gst"
	httplog "novotron/backend/internal/httpx/log"
	httpratelimit "novotron/backend/internal/httpx/ratelimit"
	"novotron/backend/internal/observability"
	"novotron/backend/internal/purchasing"
	"novotron/backend/internal/shifts"
	"novotron/backend/internal/storage"
	"novotron/backend/internal/subscriptions"
	syncsvc "novotron/backend/internal/sync"
	"novotron/backend/internal/tasks"
)

const (
	readinessTimeout = 3 * time.Second
	requestTimeout   = 30 * time.Second
	shutdownTimeout  = 10 * time.Second

	authRateLimitRequests = 30
	authRateLimitWindow   = time.Minute
	syncRateLimitRequests = 120
	syncRateLimitWindow   = time.Minute
)

type readinessChecker interface {
	Check(ctx context.Context) error
}

type serviceReadiness struct {
	database *db.DB
	minio    minioReadiness
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Stdout); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "api: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logOutput io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	level, err := httplog.ParseLevel(cfg.Log.Level)
	if err != nil {
		return err
	}
	logger := httplog.NewJSONLogger(logOutput, level)

	database, err := db.Open(ctx, cfg.Database.AppURL)
	if err != nil {
		return err
	}
	defer database.Close()

	tokenService, err := auth.NewTokenService(cfg.Auth.JWTSecret)
	if err != nil {
		return err
	}
	authService := auth.NewService(database, tokenService)
	syncService := syncsvc.NewService(database)
	subscriptionService := subscriptions.NewService(database, cfg.Subscription)
	dpdpService := dpdp.NewService(database, cfg.DPDP.PIIRetentionDays)
	s3Config := storage.S3Config{
		Endpoint:  cfg.MinIO.Endpoint,
		Bucket:    cfg.MinIO.Bucket,
		AccessKey: cfg.MinIO.AccessKey,
		SecretKey: cfg.MinIO.SecretKey,
		Region:    cfg.MinIO.Region,
	}
	taskPresigner, err := storage.NewS3Presigner(s3Config)
	if err != nil {
		return err
	}
	gstReportWriter, err := storage.NewS3ObjectWriter(s3Config)
	if err != nil {
		return err
	}
	errorCapture, err := observability.NewClient(observability.Config{
		DSN:         cfg.Observability.GlitchTipDSN,
		Environment: cfg.Environment,
		Release:     cfg.Observability.Release,
	})
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr: cfg.HTTP.Addr,
		Handler: newRouter(logger, serviceReadiness{
			database: database,
			minio: minioReadiness{
				endpoint: cfg.MinIO.Endpoint,
				client: &http.Client{
					Timeout: readinessTimeout,
				},
			},
		}, database, authService, syncService, tokenService, taskPresigner, gstReportWriter, subscriptionService, dpdpService, errorCapture),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.InfoContext(ctx, "api_listening", "addr", cfg.HTTP.Addr)
		err := server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			errCh <- nil
			return
		}
		errCh <- err
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown api server: %w", err)
		}
		if err := <-errCh; err != nil {
			return err
		}
		return nil
	}
}

func newRouter(logger *slog.Logger, readiness readinessChecker, database *db.DB, authService *auth.Service, syncService *syncsvc.Service, tokenService *auth.TokenService, taskPresigner storage.PutObjectPresigner, gstReportWriter storage.ObjectWriter, subscriptionService *subscriptions.Service, dpdpService *dpdp.Service, errorCapture observability.Capturer) http.Handler {
	router := chi.NewRouter()
	router.Use(httplog.RequestID)
	router.Use(httplog.AccessLog(logger))
	router.Use(observability.RecoveryMiddleware(logger, errorCapture))
	router.Use(middleware.Timeout(requestTimeout))

	authLimiter := httpratelimit.New(authRateLimitRequests, authRateLimitWindow)
	syncLimiter := httpratelimit.New(syncRateLimitRequests, syncRateLimitWindow)

	router.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	router.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
		defer cancel()

		if err := readiness.Check(ctx); err != nil {
			logger.WarnContext(r.Context(), "readiness_failed", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"status": "not_ready",
				"error":  err.Error(),
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	if subscriptionService != nil {
		router.Post("/v1/subscriptions/webhook", subscriptionService.HandleWebhook)
	}
	if authService != nil {
		router.Route("/v1/auth", func(r chi.Router) {
			r.Use(authLimiter.Middleware)
			r.Post("/login", authService.HandleLogin)
			r.Post("/refresh", authService.HandleRefresh)
			r.Post("/logout", authService.HandleLogout)
		})
		router.Route("/v1/devices", func(r chi.Router) {
			r.With(authLimiter.Middleware).Post("/pair", authService.HandlePairDevice)
			r.Group(func(r chi.Router) {
				r.Use(auth.AuthMiddleware(tokenService))
				r.Use(auth.RequireOwner)
				r.Use(ownerSubscriptionGuard(subscriptionService))
				r.Post("/pair-code", authService.HandleCreateDevicePairCode)
				r.Post("/{id}/revoke", authService.HandleRevokeDevice)
			})
		})
		router.Route("/v1/staff", func(r chi.Router) {
			r.Group(func(r chi.Router) {
				r.Use(auth.AuthMiddleware(tokenService))
				r.Use(auth.RequireOwner)
				r.Use(ownerSubscriptionGuard(subscriptionService))
				r.Post("/", authService.HandleCreateStaff)
				r.Get("/{id}", authService.HandleGetStaff)
				r.Post("/{id}/deactivate", authService.HandleDeactivateStaff)
				r.Post("/{id}/reactivate", authService.HandleReactivateStaff)
				r.Post("/{id}/transfer", authService.HandleTransferStaff)
				if dpdpService != nil {
					r.Get("/{id}/dpdp-export", dpdpService.HandleExportStaffPII)
					r.Post("/{id}/erase-pii", dpdpService.HandleEraseStaffPII)
				}
			})
			r.With(authLimiter.Middleware, auth.DeviceAuthMiddleware(database, tokenService)).Post("/clock-in", authService.HandleStaffClockIn)
		})
	}
	if syncService != nil {
		router.Route("/v1/sync", func(r chi.Router) {
			r.With(syncLimiter.Middleware, auth.DeviceAuthMiddleware(database, tokenService)).Post("/push", syncService.HandlePush)
			r.With(syncLimiter.Middleware, auth.DeviceAuthMiddleware(database, tokenService)).Get("/pull", syncService.HandlePull)
		})
	}
	if database != nil && tokenService != nil {
		billQueryService := billing.NewQueryService(database)
		router.Group(func(r chi.Router) {
			r.Use(auth.AuthMiddleware(tokenService))
			r.Use(auth.RequireManager)
			r.Get("/v1/bills", billQueryService.HandleListBills)
			r.Get("/v1/bills/{id}", billQueryService.HandleGetBill)
		})

		alertQueryService := alerts.NewQueryService(database)
		digestService := digest.NewService(database)
		gstReportService := gst.NewReportService(database, gstReportWriter)
		taskService := tasks.NewService(database, taskPresigner)
		router.Group(func(r chi.Router) {
			r.Use(auth.AuthMiddleware(tokenService))
			r.Use(auth.RequireOwner)
			r.Use(ownerSubscriptionGuard(subscriptionService))
			if subscriptionService != nil {
				r.Get("/v1/subscription/status", subscriptionService.HandleGetStatus)
			}
			r.Get("/v1/alerts", alertQueryService.HandleListAlerts)
			r.Get("/v1/alerts/{id}", alertQueryService.HandleGetAlert)
			r.Post("/v1/alerts/{id}/review", alertQueryService.HandleReviewAlert)
			r.Get("/v1/digest", digestService.HandleGetDigest)
			r.Post("/v1/gst/reports", gstReportService.HandleGenerateReport)
		})
		router.Group(func(r chi.Router) {
			r.Use(auth.AuthMiddleware(tokenService))
			r.Use(auth.RequireManager)
			r.Get("/v1/tasks", taskService.HandleListTasks)
			r.Post("/v1/tasks", taskService.HandleCreateTask)
			r.Post("/v1/tasks/{id}/complete", taskService.HandleCompleteTask)
			r.Post("/v1/tasks/{id}/cancel", taskService.HandleCancelTask)
		})

		shiftService := shifts.NewService(database)
		router.Group(func(r chi.Router) {
			r.Use(auth.DeviceAuthMiddleware(database, tokenService))
			r.Use(auth.StaffSessionMiddleware(tokenService))
			r.Post("/v1/shifts/open", shiftService.HandleOpen)
			r.Post("/v1/shifts/{id}/close", shiftService.HandleClose)
		})

		catalogService := catalog.NewService(database)
		purchasingService := purchasing.NewService(database, taskPresigner)
		router.Group(func(r chi.Router) {
			r.Use(auth.AuthMiddleware(tokenService))
			r.Use(auth.RequireOwner)
			r.Use(ownerSubscriptionGuard(subscriptionService))
			r.Get("/v1/ingredients", catalogService.HandleListIngredients)
			r.Post("/v1/ingredients", catalogService.HandleCreateIngredient)
			r.Get("/v1/ingredients/{id}", catalogService.HandleGetIngredient)
			r.Patch("/v1/ingredients/{id}", catalogService.HandleUpdateIngredient)
			r.Delete("/v1/ingredients/{id}", catalogService.HandleDeleteIngredient)
			r.Get("/v1/menu-items", catalogService.HandleListMenuItems)
			r.Post("/v1/menu-items", catalogService.HandleCreateMenuItem)
			r.Post("/v1/menu-items/seed-demo", catalogService.HandleSeedDemoMenu)
			r.Get("/v1/menu-items/{id}", catalogService.HandleGetMenuItem)
			r.Patch("/v1/menu-items/{id}", catalogService.HandleUpdateMenuItem)
			r.Delete("/v1/menu-items/{id}", catalogService.HandleDeleteMenuItem)
			r.Get("/v1/menu-items/{id}/recipe", catalogService.HandleGetRecipe)
			r.Put("/v1/menu-items/{id}/recipe", catalogService.HandleSetRecipe)
			r.Get("/v1/vendors", purchasingService.HandleListVendors)
			r.Post("/v1/vendors", purchasingService.HandleCreateVendor)
			r.Post("/v1/purchases", purchasingService.HandleCreatePurchase)
			r.Get("/v1/vendor-prices", purchasingService.HandleListVendorPrices)
		})
	}

	return router
}

func ownerSubscriptionGuard(subscriptionService *subscriptions.Service) func(http.Handler) http.Handler {
	if subscriptionService == nil {
		return func(next http.Handler) http.Handler {
			return next
		}
	}

	return subscriptionService.OwnerCockpitWriteGuard
}

func (r serviceReadiness) Check(ctx context.Context) error {
	if r.database == nil || r.database.Pool() == nil {
		return fmt.Errorf("database pool is not initialized")
	}
	if err := r.database.Pool().Ping(ctx); err != nil {
		return fmt.Errorf("database ping failed: %w", err)
	}
	if err := r.minio.Check(ctx); err != nil {
		return err
	}

	return nil
}

type minioReadiness struct {
	endpoint string
	client   *http.Client
}

func (m minioReadiness) Check(ctx context.Context) error {
	endpoint := strings.TrimRight(strings.TrimSpace(m.endpoint), "/")
	if endpoint == "" {
		return fmt.Errorf("minio endpoint is required")
	}

	healthURL, err := url.Parse(endpoint + "/minio/health/ready")
	if err != nil {
		return fmt.Errorf("parse minio health URL: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL.String(), nil)
	if err != nil {
		return fmt.Errorf("create minio health request: %w", err)
	}

	client := m.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("minio ping failed: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("minio ping returned status %d", resp.StatusCode)
	}

	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write json response", "error", err)
	}
}
