package domain

import "time"

type JobStatus string

const (
	JobStatusQueued      JobStatus = "queued"
	JobStatusRunning     JobStatus = "running"
	JobStatusPaused      JobStatus = "paused"
	JobStatusInterrupted JobStatus = "interrupted"
	JobStatusCompleted   JobStatus = "completed"
	JobStatusFailed      JobStatus = "failed"
	JobStatusCancelled   JobStatus = "cancelled"
)

// IsTerminal reports whether the job has reached a final state.
func (s JobStatus) IsTerminal() bool {
	switch s {
	case JobStatusCompleted, JobStatusFailed, JobStatusCancelled:
		return true
	default:
		return false
	}
}

type JobItemStatus string

const (
	JobItemStatusPending JobItemStatus = "pending"
	JobItemStatusSuccess JobItemStatus = "success"
	JobItemStatusNoData  JobItemStatus = "no_data"
	JobItemStatusFailed  JobItemStatus = "failed"
)

type EmailSettings struct {
	Enabled    bool     `json:"enabled"`
	OnSuccess  bool     `json:"on_success"`
	OnFailure  bool     `json:"on_failure"`
	OnCancel   bool     `json:"on_cancel"`
	Recipients []string `json:"recipients"`
}

type JobConfig struct {
	Currency           string        `json:"currency"`
	SelectedYears      []int         `json:"selected_years"`
	SelectedCategories []string      `json:"selected_categories"`
	EnrichOriginal     bool          `json:"enrich_original"`
	IncludeDerived     bool          `json:"include_derived"`
	ForceFresh         bool          `json:"force_fresh"`
	EmailSettings      EmailSettings `json:"email_settings"`
}

type Job struct {
	ID                 string        `json:"id"`
	OwnerUsername      string        `json:"owner_username"`
	DeliveryEmails     []string      `json:"delivery_emails"`
	Status             JobStatus     `json:"status"`
	SourceFilename     string        `json:"source_filename"`
	SourceType         string        `json:"source_type"`
	Currency           string        `json:"currency"`
	SelectedYears      []int         `json:"selected_years"`
	SelectedCategories []string      `json:"selected_categories"`
	EnrichOriginal     bool          `json:"enrich_original"`
	IncludeDerived     bool          `json:"include_derived"`
	ForceFresh         bool          `json:"force_fresh"`
	EmailSettings      EmailSettings `json:"email_settings"`
	OriginalHeaders    []string      `json:"original_headers"`
	TotalRows          int           `json:"total_rows"`
	UniqueCompanies    int           `json:"unique_companies"`
	ProcessedCount     int           `json:"processed_count"`
	SuccessCount       int           `json:"success_count"`
	FailedCount        int           `json:"failed_count"`
	NoDataCount        int           `json:"no_data_count"`
	CacheHitCount      int           `json:"cache_hit_count"`
	ErrorMessage       string        `json:"error_message"`
	ResultXlsxPath     string        `json:"result_xlsx_path"`
	CreatedAt          time.Time     `json:"created_at"`
	StartedAt          *time.Time    `json:"started_at"`
	CompletedAt        *time.Time    `json:"completed_at"`
	UpdatedAt          time.Time     `json:"updated_at"`
}

type JobItem struct {
	ID                int64             `json:"id"`
	JobID             string            `json:"job_id"`
	RowIndex          int               `json:"row_index"`
	MB                string            `json:"mb"`
	Naziv             string            `json:"naziv"`
	PrimaryIdentifier string            `json:"primary_identifier"`
	IdentifierType    string            `json:"identifier_type"`
	OriginalRow       map[string]string `json:"original_row"`
	Status            JobItemStatus     `json:"status"`
	CompanyURL        string            `json:"company_url"`
	InternalID        string            `json:"internal_id"`
	ResolvedName      string            `json:"resolved_name"`
	FinancialsJSON    string            `json:"financials_json"`
	OwnershipJSON     string            `json:"ownership_json"`
	NetworkJSON       string            `json:"network_json"`
	ErrorMessage      string            `json:"error_message"`
	Warnings          []string          `json:"warnings"`
	FromCache         bool              `json:"from_cache"`
	DurationMS        int               `json:"duration_ms"`
	ProcessedAt       *time.Time        `json:"processed_at"`
}

type ProgressEvent struct {
	Type      string    `json:"type"`
	JobID     string    `json:"job_id"`
	Status    JobStatus `json:"status"`
	Processed int       `json:"processed"`
	Total     int       `json:"total"`
	Success   int       `json:"success"`
	Failed    int       `json:"failed"`
	NoData    int       `json:"no_data"`
	CacheHits int       `json:"cache_hits"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}
