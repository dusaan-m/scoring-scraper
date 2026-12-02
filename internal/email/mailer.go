package email

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	netmail "net/mail"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/wneessen/go-mail"
)

var (
	ErrNotConfigured = errors.New("smtp mailer is not configured")
	ErrNoRecipients  = errors.New("no valid email recipients")
)

const (
	defaultSMTPPort    = 587
	defaultSMTPTimeout = 20 * time.Second
)

// SMTPConfig configures SMTP delivery for job notification emails.
type SMTPConfig struct {
	Host    string
	Port    int
	User    string
	Pass    string
	From    string
	TLS     bool
	BaseURL string
	Timeout time.Duration
	Logger  *slog.Logger
}

// LogValue redacts the SMTP password when SMTPConfig is logged with slog.
func (cfg SMTPConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("host", cfg.Host),
		slog.Int("port", cfg.Port),
		slog.String("user", cfg.User),
		slog.String("pass", "[REDACTED]"),
		slog.String("from", cfg.From),
		slog.Bool("tls", cfg.TLS),
		slog.String("base_url", cfg.BaseURL),
		slog.Duration("timeout", cfg.Timeout),
	)
}

// SMTPStatus describes whether SMTP delivery is configured and verified ready.
type SMTPStatus struct {
	Configured bool
	Verified   bool
	Ready      bool
	Reason     string
}

// Mailer sends job notification emails via SMTP.
type Mailer struct {
	cfg  SMTPConfig
	from string

	mu     sync.RWMutex
	status SMTPStatus
}

// NewMailer constructs a Mailer with sensible port/timeout/sender defaults.
func NewMailer(cfg SMTPConfig) *Mailer {
	if cfg.Port <= 0 {
		cfg.Port = defaultSMTPPort
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultSMTPTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.User = strings.TrimSpace(cfg.User)
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)

	from := strings.TrimSpace(cfg.From)
	if from == "" && cfg.User != "" {
		if parsed, err := netmail.ParseAddress(cfg.User); err == nil && parsed.Address != "" {
			from = parsed.Address
		}
	}

	status := SMTPStatus{
		Configured: false,
		Ready:      false,
		Reason:     "SMTP server is not configured",
	}
	if cfg.Host != "" && from != "" {
		if _, err := netmail.ParseAddress(from); err != nil {
			status = SMTPStatus{
				Configured: true,
				Ready:      false,
				Reason:     "SMTP sender address is invalid",
			}
		} else {
			status = SMTPStatus{
				Configured: true,
				Ready:      true,
			}
		}
	}

	return &Mailer{
		cfg:    cfg,
		from:   from,
		status: status,
	}
}

// NewMailerFromConfig creates a Mailer from application configuration.
func NewMailerFromConfig(cfg config.Config, logger *slog.Logger) *Mailer {
	return NewMailer(SMTPConfig{
		Host:    cfg.SMTPHost,
		Port:    cfg.SMTPPort,
		User:    cfg.SMTPUser,
		Pass:    cfg.SMTPPass,
		From:    cfg.SMTPFrom,
		TLS:     cfg.SMTPTLS,
		BaseURL: cfg.BaseURL,
		Logger:  logger,
	})
}

// IsConfigured reports whether the mailer has the minimum settings required to send mail.
func (m *Mailer) IsConfigured() bool {
	return m != nil && m.cfg.Host != "" && m.from != ""
}

// SMTPStatus returns the current readiness state of the SMTP mailer.
func (m *Mailer) SMTPStatus() SMTPStatus {
	if m == nil {
		return SMTPStatus{
			Configured: false,
			Ready:      false,
			Reason:     "SMTP server is not configured",
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *Mailer) setStatus(status SMTPStatus) {
	m.mu.Lock()
	m.status = status
	m.mu.Unlock()
}

// Verify checks that the mailer is configured and can dial, negotiate TLS, and
// authenticate with the configured SMTP server.
func (m *Mailer) Verify(ctx context.Context) error {
	if !m.IsConfigured() {
		if m != nil {
			m.setStatus(SMTPStatus{
				Configured: false,
				Verified:   false,
				Ready:      false,
				Reason:     "SMTP server is not configured",
			})
		}
		return ErrNotConfigured
	}
	if _, err := netmail.ParseAddress(m.from); err != nil {
		m.setStatus(SMTPStatus{
			Configured: true,
			Verified:   false,
			Ready:      false,
			Reason:     "SMTP sender address is invalid",
		})
		return fmt.Errorf("invalid SMTP_FROM address: %w", err)
	}
	client, err := m.newClient()
	if err != nil {
		m.setStatus(SMTPStatus{
			Configured: true,
			Verified:   false,
			Ready:      false,
			Reason:     "SMTP client configuration is invalid",
		})
		return fmt.Errorf("create smtp client: %w", err)
	}
	if err := client.DialWithContext(ctx); err != nil {
		m.setStatus(SMTPStatus{
			Configured: true,
			Verified:   false,
			Ready:      false,
			Reason:     "SMTP server connection or authentication failed",
		})
		return fmt.Errorf("verify smtp connection: %w", err)
	}
	_ = client.Close()
	m.setStatus(SMTPStatus{
		Configured: true,
		Verified:   true,
		Ready:      true,
	})
	return nil
}

func (m *Mailer) newClient() (*mail.Client, error) {
	opts := []mail.Option{
		mail.WithPort(m.cfg.Port),
		mail.WithTimeout(m.cfg.Timeout),
	}
	if !m.cfg.TLS {
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	} else if m.cfg.Port == 465 {
		opts = append(opts, mail.WithSSL())
	} else {
		opts = append(opts, mail.WithTLSPortPolicy(mail.TLSMandatory))
	}
	if m.cfg.User != "" {
		if !m.cfg.TLS {
			opts = append(opts, mail.WithSMTPAuth(mail.SMTPAuthPlainNoEnc))
		} else {
			opts = append(opts, mail.WithSMTPAuth(mail.SMTPAuthAutoDiscover))
		}
		opts = append(opts, mail.WithUsername(m.cfg.User), mail.WithPassword(m.cfg.Pass))
	}
	return mail.NewClient(m.cfg.Host, opts...)
}

// ShouldNotify reports whether the job's notification preferences match status.
func (m *Mailer) ShouldNotify(settings domain.EmailSettings, status NotificationStatus) bool {
	if !settings.Enabled {
		return false
	}
	switch status {
	case StatusSuccess:
		return settings.OnSuccess
	case StatusFailure:
		return settings.OnFailure
	case StatusCancelled:
		return settings.OnCancel
	default:
		return false
	}
}

// Send dispatches an email with both plain-text and HTML alternatives and an optional attachment.
func (m *Mailer) Send(
	ctx context.Context,
	recipients []string,
	subject string,
	htmlBody string,
	textBody string,
	attachmentPath string,
) error {
	if !m.IsConfigured() {
		return ErrNotConfigured
	}
	addrs, err := NormalizeRecipients(recipients)
	if err != nil {
		return err
	}
	if len(addrs) == 0 {
		return ErrNoRecipients
	}

	msg := mail.NewMsg()
	if err := msg.From(m.from); err != nil {
		return fmt.Errorf("set from address: %w", err)
	}
	if err := msg.To(addrs...); err != nil {
		return fmt.Errorf("set recipient addresses: %w", err)
	}
	msg.Subject(sanitizeHeaderText(subject))
	msg.SetBodyString(mail.TypeTextPlain, textBody)
	msg.AddAlternativeString(mail.TypeTextHTML, htmlBody)

	if trimmedAttachment := strings.TrimSpace(attachmentPath); trimmedAttachment != "" {
		if err := validateReadableFile(trimmedAttachment); err != nil {
			return err
		}
		msg.AttachFile(trimmedAttachment)
	}

	client, err := m.newClient()
	if err != nil {
		return fmt.Errorf("create smtp client: %w", err)
	}
	if err := client.DialAndSendWithContext(ctx, msg); err != nil {
		return fmt.Errorf("send email: %w", err)
	}
	return nil
}

// SendJobNotification renders and sends a terminal job notification email when enabled.
func (m *Mailer) SendJobNotification(ctx context.Context, job domain.Job, status NotificationStatus) error {
	if m == nil || !m.ShouldNotify(job.EmailSettings, status) {
		return nil
	}
	if !m.IsConfigured() {
		return ErrNotConfigured
	}

	rawRecipients := job.EmailSettings.Recipients
	if len(rawRecipients) == 0 {
		rawRecipients = job.DeliveryEmails
	}
	recipients, err := NormalizeRecipients(rawRecipients)
	if err != nil {
		return err
	}
	if len(recipients) == 0 {
		return ErrNoRecipients
	}

	attachmentPath := ""
	if candidate := strings.TrimSpace(job.ResultXlsxPath); candidate != "" {
		if err := validateReadableFile(candidate); err != nil {
			m.cfg.Logger.WarnContext(ctx, "job result workbook missing; sending notification without attachment",
				"job_id", job.ID,
				"path", candidate,
				"error", err,
			)
		} else {
			attachmentPath = candidate
		}
	}

	rendered, err := RenderJobEmail(job, status, m.cfg.BaseURL, attachmentPath)
	if err != nil {
		return err
	}
	return m.Send(ctx, recipients, rendered.Subject, rendered.HTMLBody, rendered.TextBody, attachmentPath)
}

func validateReadableFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect attachment %q: %w", path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("attachment %q is a directory", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open attachment %q: %w", path, err)
	}
	_ = f.Close()
	return nil
}
