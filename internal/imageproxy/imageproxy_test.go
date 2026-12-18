package imageproxy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAllowed(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://i.scdn.co/image/ab67616d0000b273":                       true,
		"https://is1-ssl.mzstatic.com/image/thumb/Music/x/600x600bb.jpg": true,
		"https://e-cdns-images.dzcdn.net/images/cover/x/500x500.jpg":     true,
		"http://i.scdn.co/image/x":                                       false, // not https
		"https://i.scdn.co.evil.example/image/x":                         false,
		"https://evil.example/i.scdn.co":                                 false,
		"https://user:pw@i.scdn.co/image/x":                              false,
		"https://i.scdn.co:8443/image/x":                                 false,
		"https://mzstatic.com.evil.example/x":                            false,
		"https://coverartarchive.org/release-group/x/front":              false,
		"":                    false,
		"javascript:alert(1)": false,
		"https://i.scdn.co/" + strings.Repeat("a", 1000): false,
	} {
		if got := Allowed(raw); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", raw, got, want)
		}
	}
	if Path("https://evil.example/x.jpg") != "" || !strings.HasPrefix(Path("https://i.scdn.co/image/x"), "/api/image?u=https%3A%2F%2Fi.scdn.co") {
		t.Error("Path should only name allowed images, escaped")
	}
}

func TestFetchRefusesWhatIsNotAllowedWithoutAsking(t *testing.T) {
	asked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked = true }))
	defer srv.Close()
	if _, _, err := New().Fetch(context.Background(), srv.URL+"/x.jpg"); !errors.Is(err, ErrNotAllowed) || asked {
		t.Errorf("err %v, asked %v", err, asked)
	}
}

func TestARedirectOffTheAllowedHostsIsRefused(t *testing.T) {
	p := New()
	// Swap the transport so an allowed address reaches a test server that
	// redirects somewhere else.
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/x.jpg", http.StatusFound)
	}))
	defer evil.Close()
	p.http.Transport = rewrite{to: evil.URL}
	if _, _, err := p.Fetch(context.Background(), "https://i.scdn.co/image/x"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("err = %v", err)
	}
}

func TestFetchKeepsAnImageAndRefusesWhatIsNotOne(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if strings.Contains(r.URL.Path, "page") {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>"))
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("jpeg"))
	}))
	defer srv.Close()
	p := New()
	p.http.Transport = rewrite{to: srv.URL}
	for range 2 {
		data, ct, err := p.Fetch(context.Background(), "https://i.scdn.co/image/a")
		if err != nil || string(data) != "jpeg" || ct != "image/jpeg" {
			t.Fatalf("%q %q %v", data, ct, err)
		}
	}
	if calls != 1 {
		t.Errorf("the second ask should come from the cache: %d calls", calls)
	}
	if _, _, err := p.Fetch(context.Background(), "https://i.scdn.co/page"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a page is not an image: %v", err)
	}
}

// rewrite sends every request to a test server, keeping the path.
type rewrite struct{ to string }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	u := *req.URL
	target, _ := http.NewRequest(req.Method, r.to+u.Path, nil)
	return http.DefaultTransport.RoundTrip(target)
}
