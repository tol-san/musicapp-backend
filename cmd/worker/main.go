package main

import (
	"context"
	"flag"
	"log"
	"os/signal"
	"syscall"
	"time"

	"musicapp/internal/catalog"
	"musicapp/internal/media"
	"musicapp/internal/platform/config"
	db "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/platform/queue"
	"musicapp/internal/platform/storage"
)

func main() {
	drain := flag.Bool("drain", false, "help the active worker until the transcode queue empties, without running cleanup")
	flag.Parse()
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

	workers := &media.TranscodeTrackWorker{
		Catalog:         catalog.New(pool),
		Store:           store,
		OriginalsBucket: cfg.OriginalsBucket,
		MediaBucket:     cfg.MediaBucket,
	}

	jobClient, err := queue.New(ctx, pool, workers)
	if err != nil {
		log.Fatal("initialize queue: ", err)
	}
	if err := jobClient.Start(ctx); err != nil {
		log.Fatal("start worker: ", err)
	}

	if *drain {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		defer jobClient.Stop(context.Background())
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				var pending int
				if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM transcode_jobs").Scan(&pending); err != nil {
					log.Print(err)
					continue
				}
				if pending == 0 {
					return
				}
			}
		}
	}
	cleanup := media.Cleanup{DB: pool, Queue: jobClient, Store: store, OriginalsBucket: cfg.OriginalsBucket, MediaBucket: cfg.MediaBucket}
	done := make(chan struct{})
	go func() { defer close(done); cleanup.Run(ctx) }()
	<-ctx.Done()
	<-done
	if err := jobClient.Stop(context.Background()); err != nil {
		log.Fatal("stop worker: ", err)
	}
}
