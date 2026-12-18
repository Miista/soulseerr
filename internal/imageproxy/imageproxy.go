// Package imageproxy fetches covers and artist pictures for the page, so the
// browser only ever talks to soulseerr. It fetches from the image hosts of the
// catalogues SoulSync uses and nothing else: an address is checked before it is
// fetched and again on every redirect, so neither a request nor a hostile
// answer can make soulseerr fetch anything other than a picture from them.
package imageproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrNotAllowed means the address is not an https address on an allowed host.
var ErrNotAllowed = errors.New("imageproxy: address not allowed")

// ErrUnavailable means the image could not be fetched.
var ErrUnavailable = errors.New("imageproxy: image unavailable")

const (
	maxURL     = 1000
	maxImage   = 5 << 20 // bytes; a 3000x3000 JPEG cover is well under this
	cacheBytes = 64 << 20
	ttl        = 6 * time.Hour
)

// Allowed reports whether u is an image address soulseerr may fetch: https, no
// credentials or odd port, on Spotify's, Apple's or Deezer's image hosts.
func Allowed(raw string) bool {
	if raw == "" || len(raw) > maxURL {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	return hostAllowed(strings.ToLower(u.Hostname()))
}

func hostAllowed(h string) bool {
	return h == "i.scdn.co" || strings.HasSuffix(h, ".mzstatic.com") || strings.HasSuffix(h, ".dzcdn.net")
}

// Path is the page's address for an image: soulseerr's own route with the
// original address as a parameter. An address that is not allowed has none.
func Path(raw string) string {
	if !Allowed(raw) {
		return ""
	}
	return "/api/image?u=" + url.QueryEscape(raw)
}

type entry struct {
	data []byte
	ct   string
	exp  time.Time
}

// Proxy fetches and remembers images.
type Proxy struct {
	http *http.Client

	mu    sync.Mutex
	cache map[string]entry
	size  int
}

// New returns a Proxy.
func New() *Proxy {
	return &Proxy{
		http: &http.Client{
			Timeout: 20 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 || !Allowed(req.URL.String()) {
					return fmt.Errorf("redirect to %q: %w", req.URL.Host, ErrNotAllowed)
				}
				return nil
			},
		},
		cache: map[string]entry{},
	}
}

// Fetch returns the image at raw and its content type.
func (p *Proxy) Fetch(ctx context.Context, raw string) ([]byte, string, error) {
	if !Allowed(raw) {
		return nil, "", ErrNotAllowed
	}
	p.mu.Lock()
	if e, ok := p.cache[raw]; ok && time.Now().Before(e.exp) {
		p.mu.Unlock()
		return e.data, e.ct, nil
	}
	p.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", ErrNotAllowed
	}
	req.Header.Set("Accept", "image/*")
	res, err := p.http.Do(req)
	if err != nil {
		if errors.Is(err, ErrNotAllowed) {
			return nil, "", ErrNotAllowed
		}
		return nil, "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	ct := res.Header.Get("Content-Type")
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") {
		return nil, "", fmt.Errorf("%w: answered %d %s", ErrUnavailable, res.StatusCode, ct)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxImage+1))
	if err != nil || len(data) > maxImage {
		return nil, "", fmt.Errorf("%w: too large or cut short", ErrUnavailable)
	}
	p.store(raw, entry{data: data, ct: ct, exp: time.Now().Add(ttl)})
	return data, ct, nil
}

// store keeps an image, dropping arbitrary others while the cache would be over
// its size (map order: a cheap stand-in for least recently used).
func (p *Proxy) store(key string, e entry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, old := range p.cache {
		if p.size+len(e.data) <= cacheBytes {
			break
		}
		p.size -= len(old.data)
		delete(p.cache, k)
	}
	if old, ok := p.cache[key]; ok {
		p.size -= len(old.data)
	}
	p.cache[key] = e
	p.size += len(e.data)
}
