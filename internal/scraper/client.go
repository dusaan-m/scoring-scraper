package scraper

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrSessionExpired     = errors.New("session expired")
	ErrCompanyNotFound    = errors.New("company not found")
	ErrNoFinancialData    = errors.New("no financial data")
	ErrRateLimited        = errors.New("rate limited")
)

const (
	defaultBaseURL         = "http://www.scoring.rs"
	defaultRequestTimeout  = 20 * time.Second
	defaultMaxRetries      = 3
	defaultRequestsPerSec  = 4.0
	defaultBurst           = 4
	defaultRetryBaseDelay  = 250 * time.Millisecond
	successesBeforeRecover = 5
)

const browserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// ClientConfig configures a scoring.rs client.
type ClientConfig struct {
	BaseURL           string
	InsecureTLS       bool
	Timeout           time.Duration
	MaxRetries        int
	RequestsPerSecond float64
	Burst             int
	RetryBaseDelay    time.Duration
	Logger            *slog.Logger
}

// ScoringClient communicates with scoring.rs and maintains its authenticated session.
type ScoringClient struct {
	username   string
	password   string
	cfg        ClientConfig
	httpClient *http.Client

	limiterMu  sync.Mutex
	limiter    *rate.Limiter
	baseRPS    float64
	currentRPS float64
	successes  int

	reloginMu  sync.Mutex
	sessionGen uint64
}

// NewClient creates a client with isolated cookies and a pooled HTTP transport.
func NewClient(username, password string, cfg ClientConfig) (*ScoringClient, error) {
	if strings.TrimSpace(username) == "" {
		return nil, errors.New("username must not be empty")
	}
	if strings.TrimSpace(password) == "" {
		return nil, errors.New("password must not be empty")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.BaseURL == "" {
		return nil, errors.New("base URL must not be empty")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultRequestTimeout
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = defaultMaxRetries
	}
	if cfg.RequestsPerSecond <= 0 {
		cfg.RequestsPerSecond = defaultRequestsPerSec
	}
	if cfg.Burst <= 0 {
		cfg.Burst = defaultBurst
	}
	if cfg.RetryBaseDelay <= 0 {
		cfg.RetryBaseDelay = defaultRetryBaseDelay
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}
	if cfg.InsecureTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}

	return &ScoringClient{
		username:   username,
		password:   password,
		cfg:        cfg,
		httpClient: &http.Client{Jar: jar, Transport: transport, Timeout: cfg.Timeout},
		limiter:    rate.NewLimiter(rate.Limit(cfg.RequestsPerSecond), cfg.Burst),
		baseRPS:    cfg.RequestsPerSecond,
		currentRPS: cfg.RequestsPerSecond,
	}, nil
}

// BaseURL returns the configured scoring.rs base URL.
func (c *ScoringClient) BaseURL() string {
	return c.cfg.BaseURL
}

// HTTPClient returns the underlying HTTP client.
func (c *ScoringClient) HTTPClient() *http.Client {
	return c.httpClient
}

// Login performs the scoring.rs form login and updates the session generation.
func (c *ScoringClient) Login(ctx context.Context) error {
	c.reloginMu.Lock()
	defer c.reloginMu.Unlock()
	return c.loginLocked(ctx)
}

func (c *ScoringClient) loginLocked(ctx context.Context) error {
	loginURL := c.cfg.BaseURL + "/Pristup/UlogujSe"
	getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, loginURL, nil)
	if err != nil {
		return fmt.Errorf("create login page request: %w", err)
	}
	setBrowserHeaders(getReq)
	resp, body, err := c.executeLoginRequest(getReq)
	if err != nil {
		return fmt.Errorf("get login page: %w", err)
	}
	closeResponse(resp)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("get login page: unexpected HTTP status %d", resp.StatusCode)
	}
	_ = body

	form := url.Values{
		"UserName":   {c.username},
		"Password":   {c.password},
		"RememberMe": {"false"},
	}
	postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, loginURL, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("create login request: %w", err)
	}
	setBrowserHeaders(postReq)
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, body, err = c.executeLoginRequest(postReq)
	if err != nil {
		return fmt.Errorf("submit login: %w", err)
	}
	defer closeResponse(resp)

	bodyText := string(body)
	if loginResponseURL(resp) || strings.Contains(strings.ToLower(bodyText), strings.ToLower("Logovanje je bilo neuspešno")) {
		return fmt.Errorf("%w: scoring.rs rejected the login", ErrInvalidCredentials)
	}
	if strings.Contains(strings.ToLower(bodyText), "kraj rada") &&
		strings.Contains(strings.ToLower(bodyText), strings.ToLower(c.username)) {
		c.sessionGen++
		return nil
	}
	return fmt.Errorf("login response did not confirm a successful session (HTTP %d)", resp.StatusCode)
}

func (c *ScoringClient) executeLoginRequest(req *http.Request) (*http.Response, []byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.cfg.MaxRetries; attempt++ {
		attemptReq := req.Clone(req.Context())
		if attempt > 0 && req.GetBody != nil {
			attemptReq.Body, lastErr = req.GetBody()
			if lastErr != nil {
				return nil, nil, lastErr
			}
		}
		resp, err := c.httpClient.Do(attemptReq)
		if err != nil {
			lastErr = err
			if !isRetryableTransportError(err) || attempt == c.cfg.MaxRetries {
				return nil, nil, err
			}
			if err := sleepContext(req.Context(), c.retryDelay(attempt, "")); err != nil {
				return nil, nil, err
			}
			continue
		}

		body, readErr := io.ReadAll(resp.Body)
		closeResponse(resp)
		if readErr != nil {
			lastErr = readErr
			if attempt == c.cfg.MaxRetries {
				return nil, nil, readErr
			}
			if err := sleepContext(req.Context(), c.retryDelay(attempt, resp.Header.Get("Retry-After"))); err != nil {
				return nil, nil, err
			}
			continue
		}
		if isRetryableStatus(resp.StatusCode) && attempt < c.cfg.MaxRetries {
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
				c.slowDown()
			}
			if err := sleepContext(req.Context(), c.retryDelay(attempt, resp.Header.Get("Retry-After"))); err != nil {
				return nil, nil, err
			}
			continue
		}
		c.recordSuccess(resp.StatusCode)
		resp.Body = io.NopCloser(strings.NewReader(string(body)))
		return resp, body, nil
	}
	return nil, nil, lastErr
}

// IsSessionExpired identifies responses that represent the scoring.rs login page.
func IsSessionExpired(resp *http.Response, body []byte) bool {
	if resp != nil && resp.Request != nil && resp.Request.URL != nil &&
		strings.HasSuffix(strings.ToLower(resp.Request.URL.Path), "/pristup/ulogujse") {
		return true
	}
	text := strings.ToLower(string(body))
	if strings.Contains(text, strings.ToLower("Logovanje je bilo neuspešno")) {
		return true
	}
	return strings.Contains(text, "/pristup/ulogujse") &&
		strings.Contains(text, "ulogujse") &&
		strings.Contains(text, "username") &&
		strings.Contains(text, "password")
}

func (c *ScoringClient) doAuthenticatedRequest(
	ctx context.Context,
	buildReq func(ctx context.Context) (*http.Request, error),
) (resp *http.Response, body []byte, err error) {
	c.reloginMu.Lock()
	observedGen := c.sessionGen
	c.reloginMu.Unlock()

	reloginAttempted := false
	for attempt := 0; attempt <= c.cfg.MaxRetries; attempt++ {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, nil, err
		}
		req, err := buildReq(ctx)
		if err != nil {
			return nil, nil, err
		}
		if req == nil {
			return nil, nil, errors.New("request builder returned a nil request")
		}
		setBrowserHeaders(req)
		resp, err = c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if attempt == c.cfg.MaxRetries || !isRetryableTransportError(err) {
				return nil, nil, err
			}
			if err := sleepContext(ctx, c.retryDelay(attempt, "")); err != nil {
				return nil, nil, err
			}
			continue
		}
		body, err = io.ReadAll(resp.Body)
		closeResponse(resp)
		if err != nil {
			if attempt == c.cfg.MaxRetries {
				return resp, nil, err
			}
			if err := sleepContext(ctx, c.retryDelay(attempt, resp.Header.Get("Retry-After"))); err != nil {
				return nil, nil, err
			}
			continue
		}
		resp.Body = io.NopCloser(strings.NewReader(string(body)))

		if IsSessionExpired(resp, body) {
			if reloginAttempted {
				return resp, body, ErrSessionExpired
			}
			reloginAttempted = true
			if err := c.ensureRelogin(ctx, observedGen); err != nil {
				if errors.Is(err, ErrInvalidCredentials) {
					return resp, body, err
				}
				return resp, body, fmt.Errorf("%w: automatic login failed: %v", ErrSessionExpired, err)
			}
			attempt--
			continue
		}

		if isRetryableStatus(resp.StatusCode) {
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
				c.slowDown()
			}
			if attempt < c.cfg.MaxRetries {
				if err := sleepContext(ctx, c.retryDelay(attempt, resp.Header.Get("Retry-After"))); err != nil {
					return nil, nil, err
				}
				continue
			}
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
				return resp, body, ErrRateLimited
			}
			return resp, body, nil
		}
		c.recordSuccess(resp.StatusCode)
		return resp, body, nil
	}
	return resp, body, err
}

func (c *ScoringClient) ensureRelogin(ctx context.Context, seenGen uint64) error {
	c.reloginMu.Lock()
	defer c.reloginMu.Unlock()
	if c.sessionGen != seenGen {
		return nil
	}
	return c.loginLocked(ctx)
}

func (c *ScoringClient) slowDown() {
	c.limiterMu.Lock()
	defer c.limiterMu.Unlock()
	next := c.currentRPS / 2
	if next < 0.5 {
		next = 0.5
	}
	c.currentRPS = next
	c.successes = 0
	c.limiter.SetLimit(rate.Limit(next))
	c.cfg.Logger.Warn("scoring.rs rate limited; reducing request rate", "requests_per_second", next)
}

func (c *ScoringClient) recordSuccess(status int) {
	if status >= 400 || status == http.StatusTooManyRequests {
		return
	}
	c.limiterMu.Lock()
	defer c.limiterMu.Unlock()
	c.successes++
	if c.successes < successesBeforeRecover || c.currentRPS >= c.baseRPS {
		return
	}
	c.successes = 0
	next := c.currentRPS * 1.25
	if next > c.baseRPS {
		next = c.baseRPS
	}
	c.currentRPS = next
	c.limiter.SetLimit(rate.Limit(next))
}

func (c *ScoringClient) retryDelay(attempt int, retryAfter string) time.Duration {
	if delay, ok := parseRetryAfter(retryAfter); ok {
		return delay
	}
	delay := c.cfg.RetryBaseDelay
	for i := 0; i < attempt && delay < time.Duration(1<<63-1)/2; i++ {
		delay *= 2
	}
	return delay
}

func parseRetryAfter(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
		return time.Duration(seconds * float64(time.Second)), true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	delay := time.Until(when)
	if delay < 0 {
		delay = 0
	}
	return delay, true
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func isRetryableTransportError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func setBrowserHeaders(req *http.Request) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", browserUserAgent)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	}
	if req.Header.Get("Accept-Language") == "" {
		req.Header.Set("Accept-Language", "sr-RS,sr;q=0.9,en-US;q=0.8,en;q=0.7")
	}
}

func loginResponseURL(resp *http.Response) bool {
	return resp != nil && resp.Request != nil && resp.Request.URL != nil &&
		strings.HasSuffix(strings.ToLower(resp.Request.URL.Path), "/pristup/ulogujse")
}

func closeResponse(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
