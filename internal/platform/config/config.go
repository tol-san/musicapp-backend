package config

import (
	"log"
	"os"

	"github.com/joho/godotenv"
)

type Config struct {
	Addr        string
	DatabaseURL string
	AuthSecret  string
}

func Load() Config {
	_ = godotenv.Load()
	return Config{
		Addr:        get("ADDR", ":8080"),
		DatabaseURL: must("DATABASE_URL"),
		AuthSecret:  must("AUTH_SECRET"),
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