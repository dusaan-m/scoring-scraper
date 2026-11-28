package scraper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewClientDefaultsAndValidatesCredentials(t *testing.T) {
	if _, err := NewClient(" ", "password", ClientConfig{}); err == nil {
		t.Fatal("expected empty username to be rejected")
	}
	if _, err := NewClient("username", "\t", ClientConfig{}); err == nil {
		t.Fatal("expected empty password to be rejected")
	}

	client, err := NewClient("username", "password", ClientConfig{BaseURL: "http://example.test///"})
	if err != nil {
		t.Fatal(err)
	}
	if client.BaseURL() != "http://example.test" {
		t.Fatalf("unexpected normalized URL: %q", client.BaseURL())
	}
	if client.cfg.Timeout != defaultRequestTimeout || client.cfg.MaxRetries != defaultMaxRetries {
		t.Fatalf("defaults not applied: timeout=%s retries=%d", client.cfg.Timeout, client.cfg.MaxRetries)
	}
	if client.baseRPS != defaultRequestsPerSec || client.limiter.Burst() != defaultBurst {
		t.Fatalf("rate limiter defaults not applied: rate=%v burst=%d", client.baseRPS, client.limiter.Burst())
	}
}

func TestLoginAndInvalidCredentials(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("User-Agent") == "" || r.Header.Get("Accept") == "" || r.Header.Get("Accept-Language") == "" {
				t.Error("browser headers were not set")
			}
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/Pristup/UlogujSe":
				http.SetCookie(w, &http.Cookie{Name: "initial", Value: "cookie"})
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodPost && r.URL.Path == "/Pristup/UlogujSe":
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Form.Get("UserName") != "testuser" ||
					r.Form.Get("Password") != "testpass" ||
					r.Form.Get("RememberMe") != "false" ||
					!strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
					t.Errorf("unexpected login form or content type: form=%v content-type=%q", r.Form, r.Header.Get("Content-Type"))
				}
				if _, err := r.Cookie("initial"); err != nil {
					t.Error("initial login cookie was not retained")
				}
				http.Redirect(w, r, "/home", http.StatusSeeOther)
			case r.URL.Path == "/home":
				_, _ = fmt.Fprint(w, "Kraj rada, testuser")
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		client := newTestClient(t, server.URL)
		if err := client.Login(context.Background()); err != nil {
			t.Fatal(err)
		}
		if client.sessionGen != 1 {
			t.Fatalf("session generation = %d, want 1", client.sessionGen)
		}
	})

	t.Run("rejected credentials", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				_, _ = fmt.Fprint(w, "Logovanje je bilo neuspešno")
			}
		}))
		defer server.Close()

		client := newTestClient(t, server.URL)
		err := client.Login(context.Background())
		if !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("Login() error = %v, want ErrInvalidCredentials", err)
		}
	})
}

func TestConcurrentExpiredRequestsShareOneRelogin(t *testing.T) {
	var loginCount atomic.Int32
	var expiredArrivals atomic.Int32
	releaseExpired := make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/Pristup/UlogujSe" && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/Pristup/UlogujSe" && r.Method == http.MethodPost:
			generation := loginCount.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "session", Value: fmt.Sprint(generation), Path: "/"})
			http.Redirect(w, r, "/home", http.StatusSeeOther)
		case r.URL.Path == "/home":
			_, _ = fmt.Fprint(w, "kraj rada testuser")
		case r.URL.Path == "/protected":
			cookie, err := r.Cookie("session")
			if err != nil {
				http.Error(w, "missing session cookie", http.StatusUnauthorized)
				return
			}
			if cookie.Value == "1" {
				if expiredArrivals.Add(1) == 3 {
					releaseOnce.Do(func() { close(releaseExpired) })
				}
				<-releaseExpired
				_, _ = fmt.Fprint(w, `<form action="/Pristup/UlogujSe"><input name="UserName"><input name="Password"></form>`)
				return
			}
			_, _ = fmt.Fprint(w, "ok")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, body, err := client.doAuthenticatedRequest(context.Background(), func(ctx context.Context) (*http.Request, error) {
				return http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/protected", nil)
			})
			if err == nil && (resp.StatusCode != http.StatusOK || string(body) != "ok") {
				err = fmt.Errorf("unexpected response: status=%d body=%q", resp.StatusCode, body)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if got := loginCount.Load(); got != 2 {
		t.Fatalf("login count = %d, want initial login plus one relogin", got)
	}
}

func TestRateLimitBackoffAndRecovery(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	request := func() error {
		_, _, err := client.doAuthenticatedRequest(context.Background(), func(ctx context.Context) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		})
		return err
	}
	if err := request(); err != nil {
		t.Fatal(err)
	}
	if client.currentRPS != client.baseRPS/2 {
		t.Fatalf("rate after 429 = %v, want %v", client.currentRPS, client.baseRPS/2)
	}
	for i := 0; i < successesBeforeRecover-1; i++ {
		if err := request(); err != nil {
			t.Fatal(err)
		}
	}
	if client.currentRPS <= client.baseRPS/2 {
		t.Fatalf("rate did not recover after consecutive successes: %v", client.currentRPS)
	}
}

func TestIsSessionExpired(t *testing.T) {
	resp := &http.Response{Request: &http.Request{URL: mustURL(t, "http://example.test/PRISTAC/Pristup/UlogujSe")}}
	if !IsSessionExpired(resp, nil) {
		t.Fatal("login URL should indicate an expired session")
	}
	body := []byte(`<form action="/Pristup/UlogujSe"><input name="UserName"><input name="Password"></form>`)
	if !IsSessionExpired(nil, body) {
		t.Fatal("login form should indicate an expired session")
	}
	if IsSessionExpired(nil, []byte("ordinary response")) {
		t.Fatal("ordinary response should not indicate an expired session")
	}
}

func newTestClient(t *testing.T, baseURL string) *ScoringClient {
	t.Helper()
	client, err := NewClient("testuser", "testpass", ClientConfig{
		BaseURL:           baseURL,
		Timeout:           2 * time.Second,
		MaxRetries:        1,
		RequestsPerSecond: 1000,
		Burst:             10,
		RetryBaseDelay:    time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func mustURL(t *testing.T, value string) *url.URL {
	t.Helper()
	u, err := url.Parse(value)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
