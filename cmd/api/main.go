// @title Music App API
// @version 1.0
// @description Music App Backend API
// @host localhost:8080
// @BasePath /

package main

import (
	"context"
	"log"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"musicapp/internal/analytics"
	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	"musicapp/internal/media"
	"musicapp/internal/platform/cache"
	"musicapp/internal/platform/config"
	"musicapp/internal/platform/mailer"
	db "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/platform/queue"
	"musicapp/internal/platform/storage"
	"musicapp/internal/playlists"
	"musicapp/internal/search"
	"musicapp/internal/social"
)

func main() {
	cfg := config.Load()
	ctx := context.Background()

	// Connect to MySQL
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	shared, err := cache.Open(ctx, cfg.RedisURL)
	if err != nil {
		log.Fatal(err)
	}
	defer shared.Client.Close()
	if cfg.TrustedProxyCIDR != "" {
		shared.TrustedProxy, err = netip.ParsePrefix(cfg.TrustedProxyCIDR)
		if err != nil {
			log.Fatal("invalid TRUSTED_PROXY_CIDR")
		}
	}

	// Initialize Google token verifier
	if len(cfg.GoogleClientIDs) == 0 {
		log.Fatal("GOOGLE_CLIENT_IDS is required")
	}

	googleVerifier, err := auth.NewGoogleVerifier(
		ctx,
		cfg.GoogleClientIDs,
	)
	if err != nil {
		log.Fatal("initialize Google verifier: ", err)
	}

	// Select email provider
	var emailSender mailer.Mailer

	if cfg.SMTPHost != "" {
		if cfg.SMTPFrom == "" {
			log.Fatal("SMTP_FROM is required when SMTP_HOST is configured")
		}

		emailSender = mailer.SMTP{
			Host: cfg.SMTPHost,
			Port: cfg.SMTPPort,
			User: cfg.SMTPUser,
			Pass: cfg.SMTPPass,
			From: cfg.SMTPFrom,
		}

		slog.Info("using SMTP mailer", "host", cfg.SMTPHost, "port", cfg.SMTPPort)
	} else {
		emailSender = mailer.LogMailer{}

		slog.Info("using log mailer")
	}

	// Initialize authentication service
	authSvc := auth.NewService(pool, emailSender, cfg.AuthSecret).WithCache(shared)

	store, err := storage.New(ctx, storage.Config{
		Endpoint:  cfg.R2Endpoint,
		AccessKey: cfg.R2AccessKey,
		SecretKey: cfg.R2SecretKey,
		Region:    cfg.R2Region,
	})
	if err != nil {
		log.Fatal("init storage: ", err)
	}
	if err := store.EnsureBucket(ctx, cfg.OriginalsBucket); err != nil {
		log.Fatal("ensure originals bucket: ", err)
	}
	if err := store.EnsureBucket(ctx, cfg.MediaBucket); err != nil {
		log.Fatal("ensure media bucket: ", err)
	}
	jobClient, err := queue.NewInsertOnly(ctx, pool)
	if err != nil {
		log.Fatal("initialize queue: ", err)
	}
	mediaSvc := media.NewService(store, cfg.OriginalsBucket, pool, jobClient)

	// Initialize HTTP router
	r := chi.NewRouter()

	r.Use(
		middleware.RequestID,
		middleware.Logger,
		middleware.Recoverer,
	)

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok"))
	})

	// Register authentication routes
	authH := auth.NewHandler(authSvc, googleVerifier)
	authH.Routes(r)

	searchSvc := search.NewService(pool)
	if cfg.MeiliURL != "" {
		searchSvc.StartMeili(ctx, cfg.MeiliURL, cfg.MeiliAPIKey)
	}
	search.NewHandler(searchSvc).WithCache(shared).Routes(r, authH.RequireAuth)

	signer, err := media.NewSigner(cfg.MediaCDNURL, cfg.MediaSigningSecret)
	if err != nil {
		log.Fatal(err)
	}
	if !signer.Enabled() {
		slog.Warn("streaming disabled until MEDIA_CDN_URL and MEDIA_SIGNING_SECRET are set")
	}
	cat := catalog.New(pool).WithCache(shared).WithArtwork(store, cfg.MediaBucket, cfg.MediaCDNURL)
	r.Group(func(r chi.Router) {
		r.Use(authH.RequireAuth)
		cat.Routes(r)
		playlists.Handler{DB: pool}.Routes(r)
		social.Handler{DB: pool}.Routes(r)
		media.NewHandler(mediaSvc, signer).WithCache(shared).Routes(r)
		analytics.Handler{DB: pool, Cache: shared}.Routes(r)
	})
	checks := health{pool, shared, searchSvc, cat}
	r.Get("/ready", checks.ready)
	r.Route("/admin", func(r chi.Router) {
		r.Use(authH.RequireAuth, auth.RequireAdmin(cfg.AdminEmails))
		r.Get("/health", checks.details)
		cat.AdminRoutes(r)
	})

	// Each replica can safely resume overdue releases after a restart.
	go cat.RunReleases(ctx)

	// Start API server
	slog.Info("api listening", "addr", cfg.Addr)

	log.Fatal(http.ListenAndServe(cfg.Addr, r))
}
