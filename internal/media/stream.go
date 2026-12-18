package media

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Signer struct{ origin, secret string }

func NewSigner(origin, secret string) (Signer, error) {
	if origin == "" && secret == "" {
		return Signer{}, nil
	}
	u, err := url.Parse(origin)
	local := err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != ""
	if err != nil || (!local && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" || len(secret) < 32 {
		return Signer{}, fmt.Errorf("set MEDIA_CDN_URL to an HTTPS origin and MEDIA_SIGNING_SECRET to at least 32 bytes")
	}
	return Signer{strings.TrimRight(origin, "/"), secret}, nil
}

func (s Signer) Enabled() bool { return s.secret != "" }

type Stream struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Path credentials survive relative URI resolution for variant playlists and segments.
func (s Signer) Sign(id int64) Stream {
	expires := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Second)
	mac := hmac.New(sha256.New, []byte(s.secret))
	fmt.Fprintf(mac, "%d/%d", expires.Unix(), id)
	sig := hex.EncodeToString(mac.Sum(nil))
	return Stream{fmt.Sprintf("%s/v1/%d/%s/hls/%d/master.m3u8", s.origin, expires.Unix(), sig, id), expires}
}

var mediaPath = regexp.MustCompile(`^/v1/([0-9]{10})/([a-f0-9]{64})/(hls/([1-9][0-9]{0,18})/(master\.m3u8|(64|128|256)k/(index\.m3u8|segment_[0-9]{3,}\.ts)))$`)

// VerifyPath mirrors the edge Worker for the loopback development server.
func (s Signer) VerifyPath(path string) (string, bool) {
	match := mediaPath.FindStringSubmatch(path)
	if !s.Enabled() || match == nil {
		return "", false
	}
	expiry, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || expiry <= time.Now().Unix() {
		return "", false
	}
	signature, _ := hex.DecodeString(match[2])
	mac := hmac.New(sha256.New, []byte(s.secret))
	fmt.Fprintf(mac, "%s/%s", match[1], match[4])
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return "", false
	}
	return match[3], true
}
