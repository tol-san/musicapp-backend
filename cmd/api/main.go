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

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	// Select email provider.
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

	authSvc := auth.NewService(pool, emailSender, cfg.AuthSecret)

	r := chi.NewRouter()

	r.Use(
		middleware.RequestID,
		middleware.Logger,
		middleware.Recoverer,
	)

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok"))
	})

	auth.NewHandler(authSvc).Routes(r)

	slog.Info("api listening", "addr", cfg.Addr)

	log.Fatal(http.ListenAndServe(cfg.Addr, r))
}