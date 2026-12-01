package views

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/input"
)

type LayoutProps struct {
	Title            string
	ActiveNav        string
	Username         string
	CSRFToken        string
	Theme            string
	Authenticated    bool
	ActiveJobCount   int
	FirstActiveJobID string
}

type LoginProps struct {
	CSRFToken  string
	Theme      string
	Username   string
	RememberMe bool
	Error      string
	Notice     string
}

type ETAEstimate struct {
	UniqueCompanies  int
	CacheHits        int
	LiveFetches      int
	Workers          int
	Endpoints        []string
	EstimatedSeconds int
	EstimatedDisplay string
}

type MetricItemVM struct {
	Key         string `json:"key"`
	EnglishName string `json:"english_name"`
	Tooltip     string `json:"tooltip"`
	Group       string `json:"group"`
	Source      string `json:"source"`
	ValueFormat string `json:"value_format"`
}

type MetricGroupVM struct {
	Name    string         `json:"name"`
	Metrics []MetricItemVM `json:"metrics"`
}

type PresetVM struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Currency       string   `json:"currency"`
	Years          []int    `json:"years"`
	Categories     []string `json:"categories"`
	EnrichOriginal bool     `json:"enrich_original"`
	IncludeDerived bool     `json:"include_derived"`
	BuiltIn        bool     `json:"built_in"`
}

type ValidationPreviewProps struct {
	UploadID  string
	Filename  string
	Result    *input.ValidationResult
	CSRFToken string
}

type PresetBarProps struct {
	BuiltInPresets []PresetVM
	UserPresets    []PresetVM
	CSRFToken      string
	UploadID       string
}

type ConfigureInitData struct {
	UploadID              string          `json:"upload_id"`
	SelectedSheet         string          `json:"selected_sheet"`
	MBColumn              string          `json:"mb_column"`
	NazivColumn           string          `json:"naziv_column"`
	Currency              string          `json:"currency"`
	AvailableYears        []int           `json:"available_years"`
	SelectedYears         []int           `json:"selected_years"`
	SelectedCategories    []string        `json:"selected_categories"`
	Groups                []MetricGroupVM `json:"groups"`
	EnrichOriginal        bool            `json:"enrich_original"`
	IncludeDerived        bool            `json:"include_derived"`
	IncludeDerivedTouched bool            `json:"include_derived_touched"`
	ForceFresh            bool            `json:"force_fresh"`
	EmailEnabled          bool            `json:"email_enabled"`
	EmailRecipients       string          `json:"email_recipients"`
	EmailOnSuccess        bool            `json:"email_on_success"`
	EmailOnFailure        bool            `json:"email_on_failure"`
	EmailOnCancel         bool            `json:"email_on_cancel"`
	SMTPConfigured        bool            `json:"smtp_configured"`
}

type ConfigureProps struct {
	Validation     ValidationPreviewProps
	Presets        PresetBarProps
	ETA            ETAEstimate
	InitData       ConfigureInitData
	SMTPConfigured bool
	CSRFToken      string
}

type WorkspaceProps struct {
	Layout           LayoutProps
	ActiveJobs       []domain.Job
	CloneFromJob     *domain.Job
	InitialConfigure *ConfigureProps
	UploadError      string
	PasteValue       string
}

type DashboardFeedItem struct {
	Kind       string `json:"kind"`
	RowIndex   int    `json:"row_index,omitempty"`
	MB         string `json:"mb,omitempty"`
	Naziv      string `json:"naziv,omitempty"`
	Status     string `json:"status,omitempty"`
	FromCache  bool   `json:"from_cache,omitempty"`
	DurationMS int    `json:"duration_ms,omitempty"`
	Level      string `json:"level,omitempty"`
	Message    string `json:"message,omitempty"`
	Timestamp  string `json:"timestamp,omitempty"`
}

type JobDashboardInitData struct {
	JobID             string              `json:"job_id"`
	Status            string              `json:"status"`
	Processed         int                 `json:"processed"`
	Total             int                 `json:"total"`
	UniqueCompanies   int                 `json:"unique_companies"`
	Success           int                 `json:"success"`
	Failed            int                 `json:"failed"`
	NoData            int                 `json:"no_data"`
	CacheHits         int                 `json:"cache_hits"`
	Percent           float64             `json:"percent"`
	CompaniesPerMin   float64             `json:"companies_per_min"`
	SecondsPerCompany float64             `json:"seconds_per_company"`
	ETASeconds        int64               `json:"eta_seconds"`
	ActiveCompanies   []string            `json:"active_companies"`
	ErrorMessage      string              `json:"error_message"`
	InitialFeed       []DashboardFeedItem `json:"initial_feed"`
}

type JobDashboardProps struct {
	Layout   LayoutProps
	Job      domain.Job
	InitData JobDashboardInitData
}

type ExplorerColumn struct {
	Key     string
	Label   string
	Tooltip string
	SortKey string
	Numeric bool
}

type ExplorerRow struct {
	RowIndex     int
	MB           string
	Naziv        string
	Status       domain.JobItemStatus
	FromCache    bool
	Values       []string
	AnomalyFlags []string
	Errors       string
}

type ExplorerStatusCounts struct {
	All     int
	Success int
	NoData  int
	Failed  int
	Pending int
}

type ExplorerProps struct {
	JobID              string
	Currency           string
	Query              string
	StatusFilter       string
	SelectedYear       string
	YearOptions        []string
	AnalyticsAvailable bool
	SortBy             string
	SortDir            string
	Page               int
	TotalPages         int
	TotalMatches       int
	Counts             ExplorerStatusCounts
	Columns            []ExplorerColumn
	Rows               []ExplorerRow
}

type JobHistoryProps struct {
	Layout       LayoutProps
	Jobs         []domain.Job
	StatusFilter string
	Query        string
	Page         int
	TotalPages   int
	TotalJobs    int
}

type LookupMetricRow struct {
	Key          string
	EnglishName  string
	Tooltip      string
	ValuesByYear map[int]string
}

type LookupGroupSection struct {
	GroupName string
	Rows      []LookupMetricRow
}

type LookupAnalyticsVM struct {
	Available       bool
	RevenueCAGR     string
	EBITDACAGR      string
	AvgRevenue      string
	AvgEBITDA       string
	AvgEBITDAMargin string
	AvgEmployees    string
	LatestRevYoY    string
	LatestEBITDAYoY string
	AnomalyFlags    []string
}

type LookupResultProps struct {
	Query           string
	Currency        string
	ResolvedName    string
	FullName        string
	MB              string
	PIB             string
	CompanyURL      string
	FromCache       bool
	FetchedAt       string
	Warnings        []string
	Years           []int
	SkraceniGroups  []LookupGroupSection
	KompletniGroups []LookupGroupSection
	Network         domain.NetworkData
	Analytics       LookupAnalyticsVM
	Error           string
}

type LookupPageProps struct {
	Layout        LayoutProps
	Query         string
	Currency      string
	ForceFresh    bool
	InitialResult *LookupResultProps
}

// AvailableYears returns selectable financial statement years in descending order.
func AvailableYears(now time.Time) []int {
	if now.IsZero() {
		now = time.Now()
	}
	maxYear := now.Year() - 1
	if maxYear < 2005 {
		maxYear = 2005
	}
	years := make([]int, 0, maxYear-2005+1)
	for y := maxYear; y >= 2005; y-- {
		years = append(years, y)
	}
	return years
}

// CatalogGroupVMs builds the grouped metric list in display order for templates and Alpine.
func CatalogGroupVMs() []MetricGroupVM {
	grouped := domain.MetricsByGroup()
	order := domain.GroupOrder()
	out := make([]MetricGroupVM, 0, len(order))
	for _, grp := range order {
		defs := grouped[grp]
		items := make([]MetricItemVM, 0, len(defs))
		for _, d := range defs {
			items = append(items, MetricItemVM{
				Key:         d.Key,
				EnglishName: d.EnglishName,
				Tooltip:     d.Tooltip,
				Group:       string(d.Group),
				Source:      string(d.Source),
				ValueFormat: string(d.ValueFormat),
			})
		}
		out = append(out, MetricGroupVM{
			Name:    string(grp),
			Metrics: items,
		})
	}
	return out
}

// PresetToVM converts a domain.Preset into a UI PresetVM.
func PresetToVM(p domain.Preset) PresetVM {
	return PresetVM{
		ID:             p.ID,
		Name:           p.Name,
		Currency:       p.Currency,
		Years:          append([]int(nil), p.Years...),
		Categories:     append([]string(nil), p.Categories...),
		EnrichOriginal: p.EnrichOriginal,
		IncludeDerived: p.IncludeDerived,
		BuiltIn:        p.BuiltIn,
	}
}

// PresetJSON serializes a PresetVM to JSON for data-preset attributes.
func PresetJSON(p PresetVM) string {
	b, err := json.Marshal(p)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// FormatDurationSec formats seconds into a concise human-readable duration.
func FormatDurationSec(sec int) string {
	if sec <= 0 {
		return "< 1s"
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("~%dh %dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("~%dm %ds", m, s)
	}
	return fmt.Sprintf("~%ds", s)
}

// JobStatusLabel returns a readable label for a JobStatus.
func JobStatusLabel(status domain.JobStatus) string {
	switch status {
	case domain.JobStatusQueued:
		return "Queued"
	case domain.JobStatusRunning:
		return "Running"
	case domain.JobStatusPaused:
		return "Paused"
	case domain.JobStatusInterrupted:
		return "Interrupted"
	case domain.JobStatusCompleted:
		return "Completed"
	case domain.JobStatusFailed:
		return "Failed"
	case domain.JobStatusCancelled:
		return "Cancelled"
	default:
		return string(status)
	}
}

// JobStatusChipClass returns the semantic chip class for a JobStatus.
func JobStatusChipClass(status domain.JobStatus) string {
	switch status {
	case domain.JobStatusCompleted:
		return "chip-emerald"
	case domain.JobStatusRunning:
		return "chip-blue"
	case domain.JobStatusQueued:
		return "chip-neutral"
	case domain.JobStatusPaused, domain.JobStatusInterrupted:
		return "chip-amber"
	case domain.JobStatusFailed:
		return "chip-red"
	default:
		return "chip-neutral"
	}
}

// JobStatusIsPulsing reports whether a JobStatus badge dot should pulse.
func JobStatusIsPulsing(status domain.JobStatus) bool {
	return status == domain.JobStatusRunning || status == domain.JobStatusQueued
}

// JobStatusBadgeClass returns chip classes for a JobStatus.
func JobStatusBadgeClass(status domain.JobStatus) string {
	return JobStatusChipClass(status)
}

// JobMeterClass returns the progress bar modifier class for a JobStatus.
func JobMeterClass(status domain.JobStatus) string {
	switch status {
	case domain.JobStatusCompleted:
		return "is-emerald"
	case domain.JobStatusPaused, domain.JobStatusInterrupted:
		return "is-amber"
	case domain.JobStatusFailed:
		return "is-red"
	default:
		return ""
	}
}

// ItemStatusLabel returns a readable label for a JobItemStatus.
func ItemStatusLabel(status domain.JobItemStatus) string {
	switch status {
	case domain.JobItemStatusSuccess:
		return "Success"
	case domain.JobItemStatusNoData:
		return "No Data"
	case domain.JobItemStatusFailed:
		return "Failed"
	case domain.JobItemStatusPending:
		return "Pending"
	default:
		return string(status)
	}
}

// ItemStatusChipClass returns the semantic chip class for a JobItemStatus.
func ItemStatusChipClass(status domain.JobItemStatus) string {
	switch status {
	case domain.JobItemStatusSuccess:
		return "chip-emerald"
	case domain.JobItemStatusNoData:
		return "chip-amber"
	case domain.JobItemStatusFailed:
		return "chip-red"
	default:
		return "chip-neutral"
	}
}

// ItemStatusBadgeClass returns chip classes for a JobItemStatus.
func ItemStatusBadgeClass(status domain.JobItemStatus) string {
	return ItemStatusChipClass(status)
}

// IsNegativeDisplay reports whether a formatted metric/percentage value is negative.
func IsNegativeDisplay(val string) bool {
	trimmed := strings.TrimSpace(val)
	return len(trimmed) > 1 && strings.HasPrefix(trimmed, "-")
}

// IsPositivePercent reports whether a formatted percentage string is non-zero positive.
func IsPositivePercent(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || trimmed == "-" || strings.HasPrefix(trimmed, "-") {
		return false
	}
	if !strings.HasSuffix(trimmed, "%") {
		return false
	}
	numStr := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "+"), "%"))
	if numStr == "" {
		return false
	}
	v, err := strconv.ParseFloat(numStr, 64)
	return err == nil && v > 0
}

// JobPercent returns 0..100 completion percentage for a Job.
func JobPercent(job domain.Job) float64 {
	if job.TotalRows <= 0 {
		return 0
	}
	pct := float64(job.ProcessedCount) / float64(job.TotalRows) * 100
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

// FormatJobTimestamp formats a UTC time nicely for UI display.
func FormatJobTimestamp(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// FormatPercentPtr formats a decimal rate pointer (e.g., 0.125 -> "12.5%").
func FormatPercentPtr(v *float64) string {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", (*v)*100)
}

// FormatFloatPtr formats a numeric pointer with commas and specified decimal places.
func FormatFloatPtr(v *float64, decimals int) string {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return "-"
	}
	return formatGroupedFloat(*v, decimals)
}

// FormatMetricDisplay renders a MetricValue neatly for HTML tables.
func FormatMetricDisplay(val domain.MetricValue, format domain.ValueFormat) string {
	if val.Numeric != nil && !math.IsNaN(*val.Numeric) && !math.IsInf(*val.Numeric, 0) {
		n := *val.Numeric
		switch format {
		case domain.FormatPercent:
			if strings.HasSuffix(strings.TrimSpace(val.Raw), "%") || math.Abs(n) > 1 {
				return fmt.Sprintf("%.1f%%", n)
			}
			return fmt.Sprintf("%.1f%%", n*100)
		case domain.FormatInteger:
			return formatGroupedFloat(n, 0)
		case domain.FormatRatio:
			return formatGroupedFloat(n, 2)
		case domain.FormatCurrency:
			return formatGroupedFloat(n, 2)
		}
	}
	raw := strings.TrimSpace(val.Raw)
	if raw == "" {
		return "-"
	}
	return raw
}

func formatGroupedFloat(v float64, decimals int) string {
	neg := v < 0
	if neg {
		v = -v
	}
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	intPart, fracPart, hasFrac := strings.Cut(s, ".")
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	for i := 0; i < len(intPart); i++ {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(intPart[i])
	}
	if hasFrac && decimals > 0 {
		b.WriteByte('.')
		b.WriteString(fracPart)
	}
	return b.String()
}

// FormatYearsSummary renders a concise summary of selected years.
func FormatYearsSummary(years []int) string {
	if len(years) == 0 {
		return "-"
	}
	if len(years) <= 3 {
		parts := make([]string, len(years))
		for i, y := range years {
			parts[i] = strconv.Itoa(y)
		}
		return strings.Join(parts, ", ")
	}
	minY, maxY := years[0], years[0]
	for _, y := range years[1:] {
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	return fmt.Sprintf("%d–%d (%d yrs)", minY, maxY, len(years))
}

// SortDirectionNext returns the next sort direction when clicking a column header.
func SortDirectionNext(currentSort, currentDir, targetSort string) string {
	if currentSort == targetSort && currentDir == "asc" {
		return "desc"
	}
	return "asc"
}

// FormatOwnerPercent returns the formatted percentage string and numeric width (0..100) for a share bar.
func FormatOwnerPercent(o domain.Owner) (string, int) {
	var pct float64
	has := false
	if o.Percent != nil && !math.IsNaN(*o.Percent) && !math.IsInf(*o.Percent, 0) {
		pct = *o.Percent
		has = true
	} else if raw := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(o.RawPercent), "%")); raw != "" {
		if parsed, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", "."), 64); err == nil && !math.IsNaN(parsed) {
			pct = parsed
			has = true
		}
	}
	if !has {
		if strings.TrimSpace(o.RawPercent) != "" {
			return strings.TrimSpace(o.RawPercent), 0
		}
		return "-", 0
	}
	width := int(math.Round(pct))
	if width < 0 {
		width = 0
	}
	if width > 100 {
		width = 100
	}
	return fmt.Sprintf("%.1f%%", pct), width
}

// PageRange returns visible page indices (1-based) for pagination.
func PageRange(current, total int) []int {
	if total <= 1 {
		return nil
	}
	start := current - 2
	if start < 1 {
		start = 1
	}
	end := start + 4
	if end > total {
		end = total
		start = end - 4
		if start < 1 {
			start = 1
		}
	}
	pages := make([]int, 0, end-start+1)
	for p := start; p <= end; p++ {
		pages = append(pages, p)
	}
	return pages
}

// PreviewCellValue returns a safe display string for a column in a preview row.
func PreviewCellValue(row map[string]string, col string) string {
	if row == nil || col == "" {
		return ""
	}
	return row[col]
}

// ShortID returns up to the first 8 characters of an identifier safely.
func ShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
