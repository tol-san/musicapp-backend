package media

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"musicapp/internal/platform/storage"
)

type TranscodeTrackArgs struct {
	TrackID int64 `json:"track_id"`
}

func (TranscodeTrackArgs) Kind() string { return "transcode_track" }

type TranscodeTrackWorker struct {
	river.WorkerDefaults[TranscodeTrackArgs]
	DB              *pgxpool.Pool
	Store           *storage.Client
	OriginalsBucket string
	MediaBucket     string
}

func (w *TranscodeTrackWorker) Timeout(*river.Job[TranscodeTrackArgs]) time.Duration {
	return 15 * time.Minute
}

func (w *TranscodeTrackWorker) Work(ctx context.Context, job *river.Job[TranscodeTrackArgs]) error {
	trackID := job.Args.TrackID

	if _, err := w.DB.Exec(ctx,
		`UPDATE tracks SET status='processing', updated_at=now() WHERE id=$1`, trackID); err != nil {
		return err
	}

	var originalKey string
	if err := w.DB.QueryRow(ctx,
		`SELECT original_key FROM tracks WHERE id=$1`, trackID).Scan(&originalKey); err != nil {
		return err
	}

	markFailed := func() {
		if _, err := w.DB.Exec(context.WithoutCancel(ctx),
			`UPDATE tracks SET status='failed', updated_at=now() WHERE id=$1`, trackID); err != nil {
			slog.Error("mark track failed", "track_id", trackID, "err", err)
		}
	}

	original, err := w.Store.Download(ctx, w.OriginalsBucket, originalKey)
	if err != nil {
		markFailed()
		return err
	}

	dir, err := os.MkdirTemp("", fmt.Sprintf("musicapp-track-%d-", trackID))
	if err != nil {
		markFailed()
		return err
	}
	defer os.RemoveAll(dir)

	originalPath := filepath.Join(dir, "original")
	if err := os.WriteFile(originalPath, original, 0o600); err != nil {
		markFailed()
		return err
	}

	duration, err := probeDuration(originalPath)
	if err != nil {
		slog.Error("probe failed", "track_id", trackID, "err", err)
		markFailed()
		return river.JobCancel(err)
	}

	outputDir := filepath.Join(dir, "hls")
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		markFailed()
		return err
	}
	if err := transcodeHLS(originalPath, outputDir); err != nil {
		slog.Error("transcode failed", "track_id", trackID, "err", err)
		markFailed()
		return err
	}

	prefix := fmt.Sprintf("hls/%d/", trackID)
	err = filepath.Walk(outputDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(outputDir, path)
		if err != nil {
			return err
		}
		key := prefix + filepath.ToSlash(rel)
		contentType := "application/octet-stream"
		switch strings.ToLower(filepath.Ext(rel)) {
		case ".m3u8":
			contentType = "application/vnd.apple.mpegurl"
		case ".aac":
			contentType = "audio/aac"
		case ".ts":
			contentType = "video/mp2t"
		}
		return w.Store.Upload(ctx, w.MediaBucket, key, contentType, data)
	})
	if err != nil {
		slog.Error("transcode failed", "track_id", trackID, "err", err)
		markFailed()
		return err
	}

	manifestKey := prefix + "master.m3u8"
	if _, err := w.DB.Exec(ctx,
		`UPDATE tracks
		 SET status='ready', duration_sec=$1, hls_manifest_key=$2, updated_at=now()
		 WHERE id=$3`,
		duration, manifestKey, trackID); err != nil {
		markFailed()
		return err
	}

	slog.Info("track transcoded", "track_id", trackID, "duration_sec", duration)
	return nil
}

func probeDuration(path string) (int, error) {
	cmd := exec.Command("ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "json",
		path,
	)
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe failed: %w", err)
	}

	var result struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return 0, fmt.Errorf("decode ffprobe output: %w", err)
	}
	duration, err := strconv.ParseFloat(result.Format.Duration, 64)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("invalid media duration")
	}
	return int(duration + 0.5), nil
}

func transcodeHLS(input, output string) error {
	for _, variant := range []string{"64k", "128k", "256k"} {
		if err := os.MkdirAll(filepath.Join(output, variant), 0o700); err != nil {
			return fmt.Errorf("create variant directory: %w", err)
		}
	}

	cmd := exec.Command("ffmpeg", "-y",
		"-i", input,
		"-filter_complex", "[0:a:0]asplit=3[a64][a128][a256]",
		"-map", "[a64]", "-map", "[a128]", "-map", "[a256]",
		"-c:a", "aac",
		"-b:a:0", "64k", "-b:a:1", "128k", "-b:a:2", "256k",
		"-ar", "48000",
		"-ac", "2",
		"-var_stream_map", "a:0,name:64k a:1,name:128k a:2,name:256k",
		"-hls_time", "6",
		"-hls_playlist_type", "vod",
		"-hls_segment_filename", filepath.Join(output, "%v", "segment_%03d.ts"),
		"-master_pl_name", "master.m3u8",
		filepath.Join(output, "%v", "index.m3u8"),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
