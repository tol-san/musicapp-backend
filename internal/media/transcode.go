package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"musicapp/internal/platform/queue"

	"musicapp/internal/catalog"
	"musicapp/internal/platform/storage"
)

type TranscodeTrackWorker struct {
	Catalog         *catalog.Service
	Store           *storage.Client
	OriginalsBucket string
	MediaBucket     string
}

func (w *TranscodeTrackWorker) Work(ctx context.Context, trackID int64, attempt int) error {

	originalKey, err := w.Catalog.BeginProcessing(ctx, trackID)
	if err != nil || originalKey == "" {
		return err
	}
	markFailed := func(permanent bool) {
		if !permanent && attempt < queue.MaxAttempts {
			return
		}
		failCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := w.Catalog.Failed(failCtx, trackID); err != nil {
			slog.Error("mark track failed", "track_id", trackID, "err", err)
		}
	}
	original, err := w.Store.Download(ctx, w.OriginalsBucket, originalKey)
	if err != nil {
		markFailed(false)
		return err
	}

	dir, err := os.MkdirTemp("", fmt.Sprintf("musicapp-track-%d-", trackID))
	if err != nil {
		markFailed(false)
		return err
	}
	defer os.RemoveAll(dir)

	originalPath := filepath.Join(dir, "original")
	if err := os.WriteFile(originalPath, original, 0o600); err != nil {
		markFailed(false)
		return err
	}

	duration, err := probeDuration(ctx, originalPath)
	if err != nil {
		slog.Error("probe failed", "track_id", trackID, "err", err)
		if !errors.Is(err, errInvalidAudio) {
			markFailed(false)
			return err
		}
		markFailed(true)
		return queue.ErrPermanent
	}

	outputDir := filepath.Join(dir, "hls")
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		markFailed(false)
		return err
	}
	if err := transcodeHLS(ctx, originalPath, outputDir); err != nil {
		slog.Error("transcode failed", "track_id", trackID, "err", err)
		markFailed(false)
		return err
	}

	prefix := fmt.Sprintf("hls/%d/", trackID)
	err = uploadHLS(ctx, outputDir, func(ctx context.Context, rel, mime string, data []byte) error {
		return w.Store.Upload(ctx, w.MediaBucket, prefix+rel, mime, data)
	})
	if err != nil {
		slog.Error("transcode failed", "track_id", trackID, "err", err)
		markFailed(false)
		return err
	}

	manifestKey := prefix + "master.m3u8"
	if err := w.Catalog.Ready(ctx, trackID, duration, manifestKey); err != nil {
		markFailed(false)
		return err
	}

	slog.Info("track transcoded", "track_id", trackID, "duration_sec", duration)
	return nil
}

var errInvalidAudio = errors.New("invalid audio")

const audioFormats = "mp3,wav,flac,mov,mp4,m4a,3gp,3g2,mj2,aac,ogg"

func probeDuration(ctx context.Context, path string) (int, error) {
	cmd := exec.CommandContext(ctx, "ffprobe", "-protocol_whitelist", "file", "-format_whitelist", audioFormats, "-select_streams", "a:0",
		"-v", "error",
		"-show_entries", "format=duration:stream=codec_type",
		"-of", "json",
		path,
	)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() > 0 {
			return 0, fmt.Errorf("%w: ffprobe rejected input: %v", errInvalidAudio, err)
		}
		return 0, fmt.Errorf("ffprobe failed: %w", err)
	}

	var result struct {
		Streams []struct {
			Type string `json:"codec_type"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return 0, fmt.Errorf("decode ffprobe output: %w", err)
	}
	duration, err := strconv.ParseFloat(result.Format.Duration, 64)
	if err != nil || math.IsNaN(duration) || duration < 0.5 || duration > 900 || len(result.Streams) != 1 || result.Streams[0].Type != "audio" {
		return 0, fmt.Errorf("%w: invalid media duration", errInvalidAudio)
	}
	return int(duration + 0.5), nil
}

func transcodeHLS(ctx context.Context, input, output string) error {
	for _, variant := range []string{"64k", "128k", "256k"} {
		if err := os.MkdirAll(filepath.Join(output, variant), 0o700); err != nil {
			return fmt.Errorf("create variant directory: %w", err)
		}
	}

	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-y", "-protocol_whitelist", "file", "-format_whitelist", audioFormats,
		"-i", input, "-t", "900", "-map_metadata", "-1",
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

// Bound R2 requests per track. Publish playlists only after their dependencies.
func uploadHLS(ctx context.Context, root string, put func(context.Context, string, string, []byte) error) error {
	var phases [3][]string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		phase := 0
		if rel == "master.m3u8" {
			phase = 2
		} else if filepath.Ext(rel) == ".m3u8" {
			phase = 1
		}
		phases[phase] = append(phases[phase], rel)
		return nil
	})
	if err != nil {
		return err
	}
	if len(phases[0]) == 0 || len(phases[1]) == 0 || len(phases[2]) != 1 {
		return errors.New("incomplete HLS output")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	for _, files := range phases {
		jobs := make(chan string, len(files))
		for _, rel := range files {
			jobs <- rel
		}
		close(jobs)
		var wg sync.WaitGroup
		for range min(16, len(files)) {
			wg.Go(func() {
				for rel := range jobs {
					if ctx.Err() != nil {
						return
					}
					data, err := os.ReadFile(filepath.Join(root, rel))
					if err != nil {
						cancel(err)
						return
					}
					mime := "application/octet-stream"
					switch filepath.Ext(rel) {
					case ".m3u8":
						mime = "application/vnd.apple.mpegurl"
					case ".ts":
						mime = "video/mp2t"
					case ".aac":
						mime = "audio/aac"
					}
					if err = put(ctx, filepath.ToSlash(rel), mime, data); err != nil {
						cancel(err)
						return
					}
				}
			})
		}
		wg.Wait()
		if err := context.Cause(ctx); err != nil {
			return err
		}
	}
	return nil
}
