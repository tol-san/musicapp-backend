package config

import (
	"log"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	Addr            string
	DatabaseURL     string
	AuthSecret      string
	GoogleClientIDs []string

	SMTPHost string
	SMTPPort string
	SMTPUser string
	SMTPPass string
	SMTPFrom string

	AdminEmails     []string
	R2Endpoint      string
	R2AccessKey     string
	R2SecretKey     string
	R2Region        string
	OriginalsBucket string
	MediaBucket     string
}

func Load() Config {
	_ = godotenv.Load()

	return Config{
		Addr:            get("ADDR", ":8080"),
		DatabaseURL:     must("DATABASE_URL"),
		AuthSecret:      must("AUTH_SECRET"),
		GoogleClientIDs: splitCSV(must("GOOGLE_CLIENT_IDS")),

		SMTPHost: get("SMTP_HOST", ""),
		SMTPPort: get("SMTP_PORT", "587"),
		SMTPUser: get("SMTP_USER", ""),
		SMTPPass: get("SMTP_PASS", ""),
		SMTPFrom: get("SMTP_FROM", ""),

		AdminEmails:     splitCSV(get("ADMIN_EMAILS", "")),
		R2Endpoint:      must("R2_ENDPOINT"),
		R2AccessKey:     must("R2_ACCESS_KEY"),
		R2SecretKey:     must("R2_SECRET_KEY"),
		R2Region:        get("R2_REGION", "auto"),
		OriginalsBucket: must("R2_ORIGINALS_BUCKET"),
		MediaBucket:     must("R2_MEDIA_BUCKET"),
	}
}

func get(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func must(k string) string {
	v := os.Getenv(k)
	if v == "" {
		log.Fatalf("missing env var %s", k)
	}
	return v
}

func splitCSV(value string) []string {
	var result []string

	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			result = append(result, item)
		}
	}

	return result
}
