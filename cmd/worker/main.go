package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"

	"github.com/riverqueue/river"

	"musicapp/internal/catalog"
	"musicapp/internal/media"
	"musicapp/internal/platform/config"
	"musicapp/internal/platform/db"
	"musicapp/internal/platform/queue"
	"musicapp/internal/platform/storage"
)

func main() {
	cfg := config.Load()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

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

	workers := river.NewWorkers()
	river.AddWorker(workers, &media.TranscodeTrackWorker{
		Catalog:         catalog.New(pool),
		Store:           store,
		OriginalsBucket: cfg.OriginalsBucket,
		MediaBucket:     cfg.MediaBucket,
	})

	riverClient, err := queue.New(ctx, pool, workers)
	if err != nil {
		log.Fatal("initialize queue: ", err)
	}
	if err := riverClient.Start(ctx); err != nil {
		log.Fatal("start worker: ", err)
	}

	cleanup := media.Cleanup{DB: pool, Store: store, OriginalsBucket: cfg.OriginalsBucket, MediaBucket: cfg.MediaBucket}
	done := make(chan struct{})
	go func() { defer close(done); cleanup.Run(ctx) }()
	<-ctx.Done()
	<-done
	if err := riverClient.Stop(context.Background()); err != nil {
		log.Fatal("stop worker: ", err)
	}
}
