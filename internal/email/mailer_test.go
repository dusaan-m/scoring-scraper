package email

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	netmail "net/mail"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestNormalizeRecipients(t *testing.T) {
	got, err := NormalizeRecipients([]string{
		" alice@example.com ; Bob <bob@example.com> ",
		"ALICE@example.com, ",
		"carol@example.com",
	})
	if err != nil {
		t.Fatalf("NormalizeRecipients returned unexpected error: %v", err)
	}
	want := []string{"alice@example.com", "bob@example.com", "carol@example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeRecipients = %v, want %v", got, want)
	}

	for _, bad := range [][]string{
		{"not-an-email"},
		{"alice@example.com\r\nBcc: evil@example.com"},
		{"alice@example.com, bad@"},
	} {
		if _, err := NormalizeRecipients(bad); err == nil {
			t.Fatalf("NormalizeRecipients(%v) succeeded, want error", bad)
		}
	}
}

func TestRenderJobEmailEscapingAndStatuses(t *testing.T) {
	start := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	end := start.Add(2*time.Minute + 15*time.Second)

	baseJob := domain.Job{
		ID:                 "job-123",
		SourceFilename:     `<script>alert("xss")</script>.csv`,
		Currency:           domain.CurrencyEUR,
		SelectedYears:      []int{2022, 2024, 2023, 2024},
		SelectedCategories: []string{"Scoring", "Poslovni prihodi", "EBITDA"},
		TotalRows:          10,
		UniqueCompanies:    8,
		ProcessedCount:     10,
		SuccessCount:       7,
		NoDataCount:        2,
		FailedCount:        1,
		CacheHitCount:      4,
		ErrorMessage:       `<img src=x onerror=alert(1)>`,
		StartedAt:          &start,
		CompletedAt:        &end,
	}

	cases := []struct {
		name           string
		status         NotificationStatus
		attachmentPath string
		wantSubj       string
		wantAttach     bool
	}{
		{
			name:           "success with attachment",
			status:         StatusSuccess,
			attachmentPath: "/tmp/exports/job-123.xlsx",
			wantSubj:       `[Scoring Scraper] Job Completed: <script>alert("xss")</script>.csv (7/10 succeeded)`,
			wantAttach:     true,
		},
		{
			name:           "failure without attachment",
			status:         StatusFailure,
			attachmentPath: "",
			wantSubj:       `[Scoring Scraper] Job Failed: <script>alert("xss")</script>.csv`,
			wantAttach:     false,
		},
		{
			name:           "cancelled with partial attachment",
			status:         StatusCancelled,
			attachmentPath: "/tmp/exports/job-123_partial.xlsx",
			wantSubj:       `[Scoring Scraper] Job Cancelled: <script>alert("xss")</script>.csv (10/10 processed)`,
			wantAttach:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rendered, err := RenderJobEmail(baseJob, tc.status, "https://scoring.milivojevic.tech/", tc.attachmentPath)
			if err != nil {
				t.Fatalf("RenderJobEmail: %v", err)
			}
			if rendered.Subject != tc.wantSubj {
				t.Fatalf("Subject = %q, want %q", rendered.Subject, tc.wantSubj)
			}
			if strings.Contains(rendered.HTMLBody, "<script>") || strings.Contains(rendered.HTMLBody, "<img src=x") {
				t.Fatalf("HTMLBody did not escape unsafe input:\n%s", rendered.HTMLBody)
			}
			if !strings.Contains(rendered.HTMLBody, "&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;.csv") {
				t.Fatalf("HTMLBody missing escaped source filename")
			}
			if !strings.Contains(rendered.HTMLBody, "https://scoring.milivojevic.tech/jobs/job-123") {
				t.Fatalf("HTMLBody missing dashboard link")
			}
			if tc.wantAttach {
				if !strings.Contains(rendered.HTMLBody, "https://scoring.milivojevic.tech/download/job-123") {
					t.Fatalf("HTMLBody missing download link when attachment present")
				}
				if !strings.Contains(rendered.TextBody, filepath.Base(tc.attachmentPath)) {
					t.Fatalf("TextBody missing attachment filename")
				}
			} else if strings.Contains(rendered.HTMLBody, "/download/job-123") {
				t.Fatalf("HTMLBody unexpectedly showed download link without attachment")
			}
			if !strings.Contains(rendered.TextBody, "2024, 2023, 2022") {
				t.Fatalf("TextBody missing sorted years: %s", rendered.TextBody)
			}
			if !strings.Contains(rendered.TextBody, "2m 15s") {
				t.Fatalf("TextBody missing formatted duration: %s", rendered.TextBody)
			}
			if !strings.Contains(rendered.TextBody, "4 cache hits, 6 live fetches") {
				t.Fatalf("TextBody missing cache/live fetch breakdown: %s", rendered.TextBody)
			}
		})
	}
}

func TestShouldNotifyAndValidationErrors(t *testing.T) {
	mailer := NewMailer(SMTPConfig{
		Host: "localhost",
		Port: 2525,
		From: "noreply@example.com",
		TLS:  false,
	})

	if mailer.ShouldNotify(domain.EmailSettings{Enabled: false, OnSuccess: true, OnFailure: true, OnCancel: true}, StatusSuccess) {
		t.Fatalf("disabled settings should not notify")
	}
	settings := domain.EmailSettings{Enabled: true, OnSuccess: true, OnFailure: false, OnCancel: true}
	if !mailer.ShouldNotify(settings, StatusSuccess) || mailer.ShouldNotify(settings, StatusFailure) || !mailer.ShouldNotify(settings, StatusCancelled) {
		t.Fatalf("unexpected ShouldNotify matrix result")
	}

	unconfigured := NewMailer(SMTPConfig{})
	if unconfigured.IsConfigured() {
		t.Fatalf("empty SMTPConfig should not be configured")
	}
	err := unconfigured.SendJobNotification(context.Background(), domain.Job{
		ID:            "job-1",
		EmailSettings: domain.EmailSettings{Enabled: true, OnSuccess: true, Recipients: []string{"user@example.com"}},
	}, StatusSuccess)
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unconfigured SendJobNotification error = %v, want ErrNotConfigured", err)
	}

	// Disabled job notifications succeed cleanly even when mailer is unconfigured.
	if err := unconfigured.SendJobNotification(context.Background(), domain.Job{
		ID:            "job-disabled",
		EmailSettings: domain.EmailSettings{Enabled: false},
	}, StatusSuccess); err != nil {
		t.Fatalf("disabled notification should no-op without error, got %v", err)
	}
	if status := unconfigured.SMTPStatus(); status.Configured || status.Ready {
		t.Fatalf("unconfigured SMTPStatus = %+v, want Configured=false Ready=false", status)
	}
	if err := unconfigured.Verify(context.Background()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unconfigured Verify error = %v, want ErrNotConfigured", err)
	}

	err = mailer.SendJobNotification(context.Background(), domain.Job{
		ID:            "job-no-rcpt",
		EmailSettings: domain.EmailSettings{Enabled: true, OnSuccess: true},
	}, StatusSuccess)
	if !errors.Is(err, ErrNoRecipients) {
		t.Fatalf("empty recipients error = %v, want ErrNoRecipients", err)
	}
}

func TestSMTPConfigLogValueRedactsPassword(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	cfg := SMTPConfig{
		Host: "smtp.example.com",
		Port: 587,
		User: "mailer@example.com",
		Pass: "super-secret-smtp-password",
		From: "noreply@example.com",
		TLS:  true,
	}
	logger.Info("smtp configured", "smtp", cfg)
	output := buf.String()
	if strings.Contains(output, cfg.Pass) {
		t.Fatalf("log output leaked SMTP password: %s", output)
	}
	if !strings.Contains(output, "[REDACTED]") {
		t.Fatalf("log output missing [REDACTED]: %s", output)
	}
}

func TestMailerVerifySuccessAndAuthFailure(t *testing.T) {
	srv := newMockSMTPServer(t)

	okMailer := NewMailer(SMTPConfig{
		Host:    srv.host,
		Port:    srv.port,
		User:    "smtp-user",
		Pass:    "good-pass",
		From:    "scraper@example.com",
		TLS:     false,
		Timeout: 5 * time.Second,
	})
	if err := okMailer.Verify(context.Background()); err != nil {
		t.Fatalf("Verify with valid auth failed: %v", err)
	}
	if st := okMailer.SMTPStatus(); !st.Configured || !st.Verified || !st.Ready || st.Reason != "" {
		t.Fatalf("unexpected ready SMTPStatus: %+v", st)
	}

	srv.setRejectAuth("534 5.7.9 Application-specific password required")
	badMailer := NewMailer(SMTPConfig{
		Host:    srv.host,
		Port:    srv.port,
		User:    "smtp-user",
		Pass:    "regular-pass",
		From:    "scraper@example.com",
		TLS:     false,
		Timeout: 5 * time.Second,
	})
	if err := badMailer.Verify(context.Background()); err == nil {
		t.Fatalf("expected Verify to fail when SMTP rejects AUTH")
	}
	st := badMailer.SMTPStatus()
	if !st.Configured || st.Verified || st.Ready || st.Reason == "" {
		t.Fatalf("unexpected failed SMTPStatus: %+v", st)
	}
}

func TestSendJobNotificationOverMockSMTP(t *testing.T) {
	srv := newMockSMTPServer(t)

	attachmentPath := filepath.Join(t.TempDir(), "job-report.xlsx")
	attachmentBytes := []byte("PK\x03\x04fake-xlsx-payload-for-email-attachment-test")
	if err := os.WriteFile(attachmentPath, attachmentBytes, 0o600); err != nil {
		t.Fatalf("write attachment: %v", err)
	}

	mailer := NewMailer(SMTPConfig{
		Host:    srv.host,
		Port:    srv.port,
		User:    "smtp-user",
		Pass:    "smtp-pass",
		From:    "scraper@example.com",
		TLS:     false,
		BaseURL: "https://scoring.milivojevic.tech",
		Timeout: 5 * time.Second,
	})

	start := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	end := start.Add(45 * time.Second)
	job := domain.Job{
		ID:                 "job-smtp-1",
		SourceFilename:     "companies.csv",
		Currency:           domain.CurrencyEUR,
		SelectedYears:      []int{2024, 2023},
		SelectedCategories: []string{"Scoring", "EBITDA"},
		TotalRows:          4,
		UniqueCompanies:    3,
		ProcessedCount:     4,
		SuccessCount:       4,
		CacheHitCount:      1,
		ResultXlsxPath:     attachmentPath,
		StartedAt:          &start,
		CompletedAt:        &end,
		EmailSettings: domain.EmailSettings{
			Enabled:    true,
			OnSuccess:  true,
			Recipients: []string{"first@example.com, Second <second@example.com>", "FIRST@example.com"},
		},
	}

	if err := mailer.SendJobNotification(context.Background(), job, StatusSuccess); err != nil {
		t.Fatalf("SendJobNotification failed: %v", err)
	}

	msgs := srv.messages()
	if len(msgs) != 1 {
		t.Fatalf("captured SMTP messages = %d, want 1", len(msgs))
	}
	captured := msgs[0]
	if captured.authUser != "smtp-user" || captured.authPass != "smtp-pass" {
		t.Fatalf("SMTP AUTH mismatch: user=%q pass=%q", captured.authUser, captured.authPass)
	}
	if captured.from != "scraper@example.com" {
		t.Fatalf("MAIL FROM = %q, want scraper@example.com", captured.from)
	}
	wantRcpts := []string{"first@example.com", "second@example.com"}
	if !reflect.DeepEqual(captured.rcptTo, wantRcpts) {
		t.Fatalf("RCPT TO = %v, want %v", captured.rcptTo, wantRcpts)
	}

	parsedMsg, err := netmail.ReadMessage(bytes.NewReader(captured.raw))
	if err != nil {
		t.Fatalf("parse captured MIME email: %v", err)
	}
	if got := parsedMsg.Header.Get("Subject"); !strings.Contains(got, "Job Completed: companies.csv (4/4 succeeded)") {
		t.Fatalf("Subject = %q", got)
	}

	var foundPlain, foundHTML bool
	var foundAttachment []byte
	var foundAttachmentName string

	var walkParts func(ct string, body io.Reader)
	walkParts = func(ct string, body io.Reader) {
		mediaType, params, err := mime.ParseMediaType(ct)
		if err != nil {
			t.Fatalf("ParseMediaType(%q): %v", ct, err)
		}
		if strings.HasPrefix(mediaType, "multipart/") {
			mr := multipart.NewReader(body, params["boundary"])
			for {
				part, err := mr.NextPart()
				if errors.Is(err, io.EOF) {
					return
				}
				if err != nil {
					t.Fatalf("NextPart: %v", err)
				}
				rawPart, err := io.ReadAll(part)
				if err != nil {
					t.Fatalf("read part: %v", err)
				}
				disp := part.Header.Get("Content-Disposition")
				if strings.Contains(disp, "attachment") {
					_, dispParams, _ := mime.ParseMediaType(disp)
					foundAttachmentName = dispParams["filename"]
					if strings.EqualFold(part.Header.Get("Content-Transfer-Encoding"), "base64") {
						cleaned := strings.ReplaceAll(strings.ReplaceAll(string(rawPart), "\r", ""), "\n", "")
						decoded, err := base64.StdEncoding.DecodeString(cleaned)
						if err != nil {
							t.Fatalf("decode attachment base64: %v", err)
						}
						foundAttachment = decoded
					} else {
						foundAttachment = rawPart
					}
					continue
				}
				partCT := part.Header.Get("Content-Type")
				if partCT == "" {
					partCT = "text/plain"
				}
				walkParts(partCT, bytes.NewReader(rawPart))
			}
		}
		data, err := io.ReadAll(body)
		if err != nil {
			t.Fatalf("read leaf part: %v", err)
		}
		switch mediaType {
		case "text/plain":
			if strings.Contains(string(data), "companies.csv") && strings.Contains(string(data), "https://scoring.milivojevic.tech/jobs/job-smtp-1") {
				foundPlain = true
			}
		case "text/html":
			if strings.Contains(string(data), "companies.csv") && strings.Contains(string(data), "https://scoring.milivojevic.tech/download/job-smtp-1") {
				foundHTML = true
			}
		}
	}

	walkParts(parsedMsg.Header.Get("Content-Type"), parsedMsg.Body)
	if !foundPlain {
		t.Fatalf("captured email missing text/plain body")
	}
	if !foundHTML {
		t.Fatalf("captured email missing text/html body")
	}
	if foundAttachmentName != "job-report.xlsx" {
		t.Fatalf("attachment filename = %q, want job-report.xlsx", foundAttachmentName)
	}
	if !bytes.Equal(foundAttachment, attachmentBytes) {
		t.Fatalf("attachment content mismatch: got %q, want %q", foundAttachment, attachmentBytes)
	}
}

func TestSendReturnsErrorOnSMTPRejection(t *testing.T) {
	srv := newMockSMTPServer(t)
	srv.setRejectData("550 5.7.1 Mailbox unavailable")

	mailer := NewMailer(SMTPConfig{
		Host:    srv.host,
		Port:    srv.port,
		From:    "scraper@example.com",
		TLS:     false,
		Timeout: 5 * time.Second,
	})

	err := mailer.Send(context.Background(), []string{"user@example.com"}, "Test", "<p>Hi</p>", "Hi", "")
	if err == nil || !strings.Contains(err.Error(), "550") {
		t.Fatalf("expected SMTP 550 error, got %v", err)
	}
}

type capturedSMTPMessage struct {
	authUser string
	authPass string
	from     string
	rcptTo   []string
	raw      []byte
}

type mockSMTPServer struct {
	ln   net.Listener
	host string
	port int

	mu         sync.Mutex
	rejectAuth string
	rejectData string
	captured   []capturedSMTPMessage
}

func newMockSMTPServer(t *testing.T) *mockSMTPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock SMTP: %v", err)
	}
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split mock SMTP addr: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse mock SMTP port: %v", err)
	}

	srv := &mockSMTPServer{ln: ln, host: host, port: port}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				srv.handleConn(c)
			}(conn)
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	return srv
}

func (s *mockSMTPServer) setRejectAuth(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejectAuth = msg
}

func (s *mockSMTPServer) setRejectData(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejectData = msg
}

func (s *mockSMTPServer) messages() []capturedSMTPMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]capturedSMTPMessage, len(s.captured))
	copy(out, s.captured)
	return out
}

func (s *mockSMTPServer) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)
	writeLine := func(line string) {
		_, _ = io.WriteString(conn, line+"\r\n")
	}

	writeLine("220 mock-smtp ESMTP ready")

	var current capturedSMTPMessage
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)

		switch {
		case strings.HasPrefix(upper, "EHLO"):
			writeLine("250-mock-smtp")
			writeLine("250-AUTH PLAIN")
			writeLine("250 8BITMIME")
		case strings.HasPrefix(upper, "HELO"):
			writeLine("250 mock-smtp")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			payload := strings.TrimSpace(line[len("AUTH PLAIN"):])
			if payload == "" {
				writeLine("334 ")
				resp, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				payload = strings.TrimSpace(resp)
			}
			decoded, err := base64.StdEncoding.DecodeString(payload)
			if err != nil {
				writeLine("535 5.7.8 invalid base64")
				continue
			}
			parts := strings.Split(string(decoded), "\x00")
			if len(parts) != 3 {
				writeLine("535 5.7.8 invalid PLAIN payload")
				continue
			}
			current.authUser = parts[1]
			current.authPass = parts[2]
			s.mu.Lock()
			rejectAuth := s.rejectAuth
			s.mu.Unlock()
			if rejectAuth != "" {
				writeLine(rejectAuth)
				continue
			}
			writeLine("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			current.from = extractEnvelopeAddr(line[len("MAIL FROM:"):])
			writeLine("250 2.1.0 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			current.rcptTo = append(current.rcptTo, extractEnvelopeAddr(line[len("RCPT TO:"):]))
			writeLine("250 2.1.5 OK")
		case upper == "DATA":
			writeLine("354 Start mail input; end with <CRLF>.<CRLF>")
			var raw bytes.Buffer
			for {
				dataLine, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				trimmed := strings.TrimRight(dataLine, "\r\n")
				if trimmed == "." {
					break
				}
				if strings.HasPrefix(trimmed, "..") {
					trimmed = trimmed[1:]
				}
				raw.WriteString(trimmed)
				raw.WriteString("\r\n")
			}
			s.mu.Lock()
			reject := s.rejectData
			if reject == "" {
				current.raw = raw.Bytes()
				s.captured = append(s.captured, current)
			}
			s.mu.Unlock()
			if reject != "" {
				writeLine(reject)
			} else {
				writeLine("250 2.0.0 OK queued")
			}
			current = capturedSMTPMessage{authUser: current.authUser, authPass: current.authPass}
		case upper == "RSET":
			current = capturedSMTPMessage{authUser: current.authUser, authPass: current.authPass}
			writeLine("250 2.0.0 OK")
		case upper == "NOOP":
			writeLine("250 2.0.0 OK")
		case upper == "QUIT":
			writeLine("221 2.0.0 Bye")
			return
		default:
			writeLine("502 5.5.2 Command not recognized")
		}
	}
}

func extractEnvelopeAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '<'); idx >= 0 {
		if end := strings.IndexByte(s[idx+1:], '>'); end >= 0 {
			return s[idx+1 : idx+1+end]
		}
	}
	if parsed, err := netmail.ParseAddress(s); err == nil {
		return parsed.Address
	}
	return s
}
