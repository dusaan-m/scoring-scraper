package email

import (
	"bytes"
	"fmt"
	htmltmpl "html/template"
	"net/mail"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	texttmpl "text/template"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

// NotificationStatus represents the terminal job state reported in an email.
type NotificationStatus string

const (
	StatusSuccess   NotificationStatus = "success"
	StatusFailure   NotificationStatus = "failure"
	StatusCancelled NotificationStatus = "cancelled"
)

// RenderedEmail holds the rendered subject and multipart message bodies.
type RenderedEmail struct {
	Subject  string
	HTMLBody string
	TextBody string
}

type jobEmailTemplateData struct {
	JobID              string
	SourceFilename     string
	Currency           string
	Years              string
	CategoriesCount    int
	CategoriesSummary  string
	TotalRows          int
	UniqueCompanies    int
	ProcessedCount     int
	SuccessCount       int
	NoDataCount        int
	FailedCount        int
	CacheHitCount      int
	LiveFetchCount     int
	ErrorMessage       string
	StartedAt          string
	FinishedAt         string
	Duration           string
	JobURL             string
	DownloadURL        string
	HasAttachment      bool
	AttachmentFilename string
	StatusLabel        string
	AccentColor        string
	BadgeBgColor       string
	BadgeTextColor     string
	ShowErrorBox       bool
}

var (
	jobHTMLTemplate = htmltmpl.Must(htmltmpl.New("job_email_html").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>{{.StatusLabel}}</title>
</head>
<body style="margin:0;padding:24px;background-color:#f4f4f5;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#18181b;">
  <table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:640px;margin:0 auto;background-color:#ffffff;border:1px solid #e4e4e7;border-radius:8px;overflow:hidden;">
    <tr>
      <td style="background-color:{{.AccentColor}};padding:20px 24px;color:#ffffff;">
        <div style="font-size:12px;text-transform:uppercase;letter-spacing:0.06em;opacity:0.9;">Scoring Scraper Notification</div>
        <h1 style="margin:6px 0 0 0;font-size:20px;font-weight:600;line-height:1.3;">Job {{.StatusLabel}}: {{.SourceFilename}}</h1>
      </td>
    </tr>
    <tr>
      <td style="padding:24px;">
        <div style="margin-bottom:18px;">
          <span style="display:inline-block;padding:4px 10px;border-radius:9999px;font-size:12px;font-weight:600;background-color:{{.BadgeBgColor}};color:{{.BadgeTextColor}};">{{.StatusLabel}}</span>
          <span style="margin-left:8px;font-size:13px;color:#52525b;">Job ID: <code style="background:#f4f4f5;padding:2px 6px;border-radius:4px;">{{.JobID}}</code></span>
        </div>

        {{if .ShowErrorBox}}
        <div style="margin-bottom:20px;padding:12px 14px;border-left:4px solid {{.AccentColor}};background-color:#fef2f2;border-radius:4px;color:#7f1d1d;font-size:14px;">
          <strong>Details:</strong> {{.ErrorMessage}}
        </div>
        {{end}}

        <table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="border-collapse:collapse;margin-bottom:20px;font-size:14px;">
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;width:42%;">Source</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;font-weight:500;">{{.SourceFilename}}</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Currency</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;font-weight:500;">{{.Currency}}</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Years</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;font-weight:500;">{{.Years}}</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Categories ({{.CategoriesCount}})</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;">{{.CategoriesSummary}}</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Rows / Unique Companies</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;font-weight:500;">{{.TotalRows}} rows / {{.UniqueCompanies}} unique</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Processed</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;font-weight:500;">{{.ProcessedCount}} of {{.TotalRows}}</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Results Breakdown</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;">{{.SuccessCount}} succeeded, {{.NoDataCount}} no data, {{.FailedCount}} failed</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Cache / Live Fetches</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;">{{.CacheHitCount}} cache hits, {{.LiveFetchCount}} live fetches</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Started At</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;">{{.StartedAt}}</td>
          </tr>
          <tr>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;color:#52525b;">Finished At</td>
            <td style="padding:8px 0;border-bottom:1px solid #e4e4e7;">{{.FinishedAt}}</td>
          </tr>
          <tr>
            <td style="padding:8px 0;color:#52525b;">Duration</td>
            <td style="padding:8px 0;">{{.Duration}}</td>
          </tr>
        </table>

        {{if .HasAttachment}}
        <div style="margin-bottom:20px;padding:12px 14px;background-color:#f4f4f5;border-radius:6px;font-size:13px;color:#27272a;">
          Attached workbook: <strong>{{.AttachmentFilename}}</strong>
        </div>
        {{end}}

        {{if or .JobURL .DownloadURL}}
        <div style="margin-top:20px;">
          {{if .JobURL}}
          <a href="{{.JobURL}}" style="display:inline-block;padding:10px 16px;background-color:{{.AccentColor}};color:#ffffff;text-decoration:none;border-radius:6px;font-size:14px;font-weight:600;margin-right:10px;">Open Job Dashboard</a>
          {{end}}
          {{if and .DownloadURL .HasAttachment}}
          <a href="{{.DownloadURL}}" style="display:inline-block;padding:10px 16px;background-color:#27272a;color:#ffffff;text-decoration:none;border-radius:6px;font-size:14px;font-weight:600;">Download Excel</a>
          {{end}}
        </div>
        {{end}}
      </td>
    </tr>
  </table>
</body>
</html>`))

	jobTextTemplate = texttmpl.Must(texttmpl.New("job_email_text").Parse(`Scoring Scraper Notification
============================
Status: {{.StatusLabel}}
Job ID: {{.JobID}}
Source: {{.SourceFilename}}
Currency: {{.Currency}}
Years: {{.Years}}
Categories ({{.CategoriesCount}}): {{.CategoriesSummary}}
Rows / Unique Companies: {{.TotalRows}} rows / {{.UniqueCompanies}} unique
Processed: {{.ProcessedCount}} of {{.TotalRows}}
Breakdown: {{.SuccessCount}} succeeded, {{.NoDataCount}} no data, {{.FailedCount}} failed
Cache / Live: {{.CacheHitCount}} cache hits, {{.LiveFetchCount}} live fetches
Started At: {{.StartedAt}}
Finished At: {{.FinishedAt}}
Duration: {{.Duration}}
{{if .ShowErrorBox}}
Details: {{.ErrorMessage}}
{{end}}{{if .HasAttachment}}
Attachment: {{.AttachmentFilename}}
{{end}}{{if .JobURL}}
Job Dashboard: {{.JobURL}}
{{end}}{{if and .DownloadURL .HasAttachment}}Download Excel: {{.DownloadURL}}
{{end}}`))
)

// NormalizeRecipients splits comma/semicolon-separated recipient strings,
// validates each email address, guards against header injection, and deduplicates
// case-insensitively while preserving order.
func NormalizeRecipients(recipients []string) ([]string, error) {
	result := make([]string, 0, len(recipients))
	seen := make(map[string]struct{}, len(recipients))

	for _, entry := range recipients {
		if strings.ContainsAny(entry, "\r\n") {
			return nil, fmt.Errorf("recipient %q contains invalid line break characters", entry)
		}
		parts := strings.FieldsFunc(entry, func(r rune) bool {
			return r == ',' || r == ';'
		})
		for _, part := range parts {
			token := strings.TrimSpace(part)
			if token == "" {
				continue
			}
			if strings.ContainsAny(token, "\r\n") {
				return nil, fmt.Errorf("recipient %q contains invalid line break characters", token)
			}
			parsed, err := mail.ParseAddress(token)
			if err != nil || parsed.Address == "" || strings.ContainsAny(parsed.Address, "\r\n") {
				return nil, fmt.Errorf("invalid email recipient %q", token)
			}
			key := strings.ToLower(parsed.Address)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			result = append(result, parsed.Address)
		}
	}
	return result, nil
}

// RenderJobEmail builds the subject, HTML body, and plain-text body for a job notification.
func RenderJobEmail(job domain.Job, status NotificationStatus, baseURL, attachmentPath string) (RenderedEmail, error) {
	statusLabel, accentColor, badgeBg, badgeText, err := statusAppearance(status)
	if err != nil {
		return RenderedEmail{}, err
	}

	sourceDisplay := strings.TrimSpace(job.SourceFilename)
	if sourceDisplay == "" {
		sourceDisplay = "Direct input"
	}
	subjectTarget := strings.TrimSpace(job.SourceFilename)
	if subjectTarget == "" {
		subjectTarget = strings.TrimSpace(job.ID)
	}
	if subjectTarget == "" {
		subjectTarget = "Direct input"
	}
	subjectTarget = sanitizeHeaderText(subjectTarget)

	var subject string
	switch status {
	case StatusSuccess:
		subject = fmt.Sprintf("[Scoring Scraper] Job Completed: %s (%d/%d succeeded)", subjectTarget, job.SuccessCount, job.TotalRows)
	case StatusFailure:
		subject = fmt.Sprintf("[Scoring Scraper] Job Failed: %s", subjectTarget)
	case StatusCancelled:
		subject = fmt.Sprintf("[Scoring Scraper] Job Cancelled: %s (%d/%d processed)", subjectTarget, job.ProcessedCount, job.TotalRows)
	}

	currency := strings.TrimSpace(job.Currency)
	if currency == "" {
		currency = "-"
	}
	years := formatYearsDesc(job.SelectedYears)
	if years == "" {
		years = "-"
	}
	catSummary := summarizeCategories(job.SelectedCategories, 8)
	if catSummary == "" {
		catSummary = "-"
	}

	liveFetches := job.ProcessedCount - job.CacheHitCount
	if liveFetches < 0 {
		liveFetches = 0
	}

	var finishTime *time.Time
	if job.CompletedAt != nil {
		t := job.CompletedAt.UTC()
		finishTime = &t
	} else if !job.UpdatedAt.IsZero() {
		t := job.UpdatedAt.UTC()
		finishTime = &t
	}

	startedStr := "-"
	if job.StartedAt != nil {
		startedStr = job.StartedAt.UTC().Format("2006-01-02 15:04:05 UTC")
	}
	finishedStr := "-"
	if finishTime != nil {
		finishedStr = finishTime.UTC().Format("2006-01-02 15:04:05 UTC")
	}
	durationStr := formatDuration(job.StartedAt, finishTime)

	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	var jobURL, downloadURL string
	if trimmedBase != "" && strings.TrimSpace(job.ID) != "" {
		escapedID := url.PathEscape(job.ID)
		jobURL = trimmedBase + "/jobs/" + escapedID
		downloadURL = trimmedBase + "/download/" + escapedID
	}

	trimmedAttachment := strings.TrimSpace(attachmentPath)
	attachmentName := ""
	if trimmedAttachment != "" {
		attachmentName = filepath.Base(trimmedAttachment)
	}

	errMsg := strings.TrimSpace(job.ErrorMessage)
	data := jobEmailTemplateData{
		JobID:              job.ID,
		SourceFilename:     sourceDisplay,
		Currency:           currency,
		Years:              years,
		CategoriesCount:    len(job.SelectedCategories),
		CategoriesSummary:  catSummary,
		TotalRows:          job.TotalRows,
		UniqueCompanies:    job.UniqueCompanies,
		ProcessedCount:     job.ProcessedCount,
		SuccessCount:       job.SuccessCount,
		NoDataCount:        job.NoDataCount,
		FailedCount:        job.FailedCount,
		CacheHitCount:      job.CacheHitCount,
		LiveFetchCount:     liveFetches,
		ErrorMessage:       errMsg,
		StartedAt:          startedStr,
		FinishedAt:         finishedStr,
		Duration:           durationStr,
		JobURL:             jobURL,
		DownloadURL:        downloadURL,
		HasAttachment:      trimmedAttachment != "",
		AttachmentFilename: attachmentName,
		StatusLabel:        statusLabel,
		AccentColor:        accentColor,
		BadgeBgColor:       badgeBg,
		BadgeTextColor:     badgeText,
		ShowErrorBox:       errMsg != "",
	}

	var htmlBuf bytes.Buffer
	if err := jobHTMLTemplate.Execute(&htmlBuf, data); err != nil {
		return RenderedEmail{}, fmt.Errorf("render HTML email: %w", err)
	}
	var textBuf bytes.Buffer
	if err := jobTextTemplate.Execute(&textBuf, data); err != nil {
		return RenderedEmail{}, fmt.Errorf("render text email: %w", err)
	}

	return RenderedEmail{
		Subject:  subject,
		HTMLBody: htmlBuf.String(),
		TextBody: textBuf.String(),
	}, nil
}

func statusAppearance(status NotificationStatus) (label, accent, badgeBg, badgeText string, err error) {
	switch status {
	case StatusSuccess:
		return "Completed", "#16a34a", "#dcfce7", "#166534", nil
	case StatusFailure:
		return "Failed", "#dc2626", "#fee2e2", "#991b1b", nil
	case StatusCancelled:
		return "Cancelled", "#d97706", "#fef3c7", "#92400e", nil
	default:
		return "", "", "", "", fmt.Errorf("unknown email notification status %q", status)
	}
}

func formatYearsDesc(years []int) string {
	if len(years) == 0 {
		return ""
	}
	sorted := append([]int(nil), years...)
	sort.Sort(sort.Reverse(sort.IntSlice(sorted)))
	out := make([]string, 0, len(sorted))
	var prev int
	for i, year := range sorted {
		if i > 0 && year == prev {
			continue
		}
		prev = year
		out = append(out, strconv.Itoa(year))
	}
	return strings.Join(out, ", ")
}

func summarizeCategories(categories []string, limit int) string {
	if len(categories) == 0 {
		return ""
	}
	if limit <= 0 || len(categories) <= limit {
		return strings.Join(categories, ", ")
	}
	return fmt.Sprintf("%s +%d more", strings.Join(categories[:limit], ", "), len(categories)-limit)
}

func formatDuration(startedAt, finishedAt *time.Time) string {
	if startedAt == nil || finishedAt == nil {
		return "-"
	}
	d := finishedAt.Sub(*startedAt)
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return "< 1s"
	}
	d = d.Round(time.Second)
	hours := int(d / time.Hour)
	minutes := int((d % time.Hour) / time.Minute)
	seconds := int((d % time.Minute) / time.Second)
	switch {
	case hours > 0:
		return fmt.Sprintf("%dh %dm %ds", hours, minutes, seconds)
	case minutes > 0:
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

func sanitizeHeaderText(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
}
