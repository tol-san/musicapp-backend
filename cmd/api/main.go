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

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"musicapp/internal/auth"
	"musicapp/internal/platform/config"
	"musicapp/internal/platform/db"
	"musicapp/internal/platform/mailer"
)

func main() {
	cfg := config.Load()
	ctx := context.Background()

	// Connect to PostgreSQL
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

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
	authSvc := auth.NewService(pool, emailSender, cfg.AuthSecret)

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
	auth.NewHandler(authSvc, googleVerifier).Routes(r)

	// Start API server
	slog.Info("api listening", "addr", cfg.Addr)

	log.Fatal(http.ListenAndServe(cfg.Addr, r))
}
