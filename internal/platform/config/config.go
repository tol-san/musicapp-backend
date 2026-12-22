package config

import (
	"log"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	MeiliURL         string
	MeiliAPIKey      string
	Addr             string
	DatabaseURL      string
	RedisURL         string
	TrustedProxyCIDR string
	AuthSecret       string
	GoogleClientIDs  []string

	SMTPHost string
	SMTPPort string
	SMTPUser string
	SMTPPass string
	SMTPFrom string

	AdminEmails        []string
	R2Endpoint         string
	R2AccessKey        string
	R2SecretKey        string
	R2Region           string
	OriginalsBucket    string
	MediaBucket        string
	MediaCDNURL        string
	MediaSigningSecret string
}

func Load() Config {
	_ = godotenv.Load()

	return Config{
		MeiliURL:         os.Getenv("MEILI_URL"),
		MeiliAPIKey:      os.Getenv("MEILI_API_KEY"),
		Addr:             get("ADDR", ":8080"),
		DatabaseURL:      must("DATABASE_URL"),
		TrustedProxyCIDR: os.Getenv("TRUSTED_PROXY_CIDR"),
		RedisURL:         get("REDIS_URL", "redis://127.0.0.1:6379/0"),
		AuthSecret:       must("AUTH_SECRET"),
		GoogleClientIDs:  splitCSV(must("GOOGLE_CLIENT_IDS")),

		SMTPHost: get("SMTP_HOST", ""),
		SMTPPort: get("SMTP_PORT", "587"),
		SMTPUser: get("SMTP_USER", ""),
		SMTPPass: get("SMTP_PASS", ""),
		SMTPFrom: get("SMTP_FROM", ""),

		AdminEmails:        splitCSV(get("ADMIN_EMAILS", "")),
		R2Endpoint:         must("R2_ENDPOINT"),
		R2AccessKey:        must("R2_ACCESS_KEY"),
		R2SecretKey:        must("R2_SECRET_KEY"),
		R2Region:           get("R2_REGION", "auto"),
		OriginalsBucket:    must("R2_ORIGINALS_BUCKET"),
		MediaBucket:        must("R2_MEDIA_BUCKET"),
		MediaCDNURL:        os.Getenv("MEDIA_CDN_URL"),
		MediaSigningSecret: os.Getenv("MEDIA_SIGNING_SECRET"),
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
