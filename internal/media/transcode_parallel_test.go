package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestUploadHLSPhases(t *testing.T) {
	dir := t.TempDir()
	for _, variant := range []string{"64k", "128k", "256k"} {
		if err := os.Mkdir(filepath.Join(dir, variant), 0700); err != nil {
			t.Fatal(err)
		}
		for i := -1; i < 10; i++ {
			name := fmt.Sprintf("segment_%03d.ts", i)
			if i < 0 {
				name = "index.m3u8"
			}
			if err := os.WriteFile(filepath.Join(dir, variant, name), []byte("test"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "master.m3u8"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	var active, segments, playlists, master atomic.Int32
	var parallel atomic.Bool
	err := uploadHLS(t.Context(), dir, func(_ context.Context, key, mime string, data []byte) error {
		n := active.Add(1)
		defer active.Add(-1)
		if n > 16 || string(data) != "test" {
			t.Error(key, n)
		}
		if mime == "video/mp2t" {
			if n > 1 {
				parallel.Store(true)
			}
			time.Sleep(time.Millisecond)
			segments.Add(1)
		} else if key == "master.m3u8" {
			if playlists.Load() != 3 {
				t.Error("early master")
			}
			master.Add(1)
		} else {
			if segments.Load() != 30 {
				t.Error("early variant")
			}
			playlists.Add(1)
		}
		return nil
	})
	if err != nil || !parallel.Load() || master.Load() != 1 {
		t.Fatal("phase check failed", err)
	}
	fail := errors.New("upload error")
	err = uploadHLS(t.Context(), dir, func(_ context.Context, key, mime string, data []byte) error {
		if filepath.Ext(key) == ".m3u8" {
			t.Error("published incomplete stream")
		}
		return fail
	})
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
}
