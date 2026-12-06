package media

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"musicapp/internal/platform/storage"
)

const (
	MaxUploadBytes  = 200 << 20 // 200 MB
	uploadTTL       = 15 * time.Minute
	OriginalsPrefix = "originals/"
)

var (
	ErrBadType = errors.New("unsupported audio type")
	ErrBadSize = errors.New("invalid file size")
)

// content-type -> extension
var allowedTypes = map[string]string{
	"audio/mpeg":   "mp3",
	"audio/mp3":    "mp3",
	"audio/wav":    "wav",
	"audio/x-wav":  "wav",
	"audio/flac":   "flac",
	"audio/x-flac": "flac",
	"audio/mp4":    "m4a",
	"audio/x-m4a":  "m4a",
	"audio/aac":    "aac",
	"audio/ogg":    "ogg",
}

type Service struct {
	store           *storage.Client
	originalsBucket string
}

func NewService(store *storage.Client, originalsBucket string) *Service {
	return &Service{store: store, originalsBucket: originalsBucket}
}

type UploadTicket struct {
	Key       string            `json:"key"`
	URL       string            `json:"upload_url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresIn int               `json:"expires_in"`
}

func (s *Service) CreateUpload(ctx context.Context, contentType string, size int64) (UploadTicket, error) {
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	ext, ok := allowedTypes[contentType]
	if !ok {
		return UploadTicket{}, ErrBadType
	}
	if size <= 0 || size > MaxUploadBytes {
		return UploadTicket{}, ErrBadSize
	}

	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return UploadTicket{}, err
	}
	now := time.Now().UTC()
	key := fmt.Sprintf("%s%04d/%02d/%s.%s",
		OriginalsPrefix, now.Year(), int(now.Month()), hex.EncodeToString(id), ext)

	p, err := s.store.PresignPut(ctx, s.originalsBucket, key, contentType, size, uploadTTL)
	if err != nil {
		return UploadTicket{}, err
	}

	return UploadTicket{
		Key:       key,
		URL:       p.URL,
		Method:    "PUT",
		Headers:   p.Headers,
		ExpiresIn: int(uploadTTL.Seconds()),
	}, nil
}
