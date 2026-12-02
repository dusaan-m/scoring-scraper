package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/input"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web/views"
	"github.com/dusaan-m/scoring-scraper/internal/worker"
)

func (s *server) handleWorkspaceGet(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}

	var activeJobs []domain.Job
	if s.deps.Store != nil {
		allJobs, _, err := s.deps.Store.ListJobsByOwner(r.Context(), store.ListJobsFilter{
			OwnerUsername: session.Username,
			Limit:         25,
		})
		if err == nil {
			for _, job := range allJobs {
				switch job.Status {
				case domain.JobStatusQueued, domain.JobStatusRunning, domain.JobStatusPaused:
					activeJobs = append(activeJobs, job)
				}
			}
		}
	}

	props := views.WorkspaceProps{
		Layout:     s.layoutProps(r, "New Scrape", "workspace"),
		ActiveJobs: activeJobs,
	}

	if cloneID := strings.TrimSpace(r.URL.Query().Get("clone")); cloneID != "" && s.deps.Store != nil {
		clonedJob, err := s.deps.Store.GetJob(r.Context(), cloneID)
		if errors.Is(err, store.ErrNotFound) {
			props.UploadError = "The job you tried to clone could not be found."
		} else if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		} else if !RequireOwner(w, session, clonedJob.OwnerUsername) {
			return
		} else {
			items, err := s.deps.Store.GetJobItems(r.Context(), clonedJob.ID)
			if err != nil {
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			table := buildTabularDataFromJob(clonedJob, items)
			if len(table.Rows) > 0 {
				upload := &StagedUpload{
					OwnerUsername: session.Username,
					Filename:      clonedJob.SourceFilename,
					SourceType:    firstNonEmpty(clonedJob.SourceType, "csv"),
					ClonedTable:   table,
				}
				uploadID := s.uploads.Put(upload)
				validation := input.Validate(table, input.ColumnMapping{})
				cfgProps, err := s.buildConfigureProps(r, session, uploadID, upload.Filename, validation, clonedJob)
				if err == nil {
					props.CloneFromJob = clonedJob
					props.InitialConfigure = &cfgProps
				}
			} else {
				props.UploadError = "Cloned job has no company rows to pre-fill."
			}
		}
	}

	renderTempl(w, r, http.StatusOK, views.WorkspacePage(props))
}

func (s *server) handleWorkspaceUpload(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+1<<20)
	if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Failed to read uploaded file (max 25 MB)."))
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Please choose a CSV or XLSX file to upload."))
		return
	}
	defer file.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Could not read uploaded file bytes."))
		return
	}
	if len(rawBytes) == 0 {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Uploaded file is empty."))
		return
	}
	if len(rawBytes) > maxUploadBytes {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Uploaded file exceeds the 25 MB limit."))
		return
	}

	ext := strings.ToLower(filepath.Ext(header.Filename))
	var sourceType string
	switch ext {
	case ".csv", ".txt":
		sourceType = "csv"
	case ".xlsx":
		sourceType = "xlsx"
	default:
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(fmt.Sprintf("Unsupported file type %q. Please upload a .csv or .xlsx file.", ext)))
		return
	}

	upload := &StagedUpload{
		OwnerUsername: session.Username,
		Filename:      filepath.Base(header.Filename),
		SourceType:    sourceType,
		RawBytes:      rawBytes,
	}
	table, err := s.uploads.Parse(upload, "")
	if err != nil {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(fmt.Sprintf("Could not parse %s: %v", upload.Filename, err)))
		return
	}

	uploadID := s.uploads.Put(upload)
	validation := input.Validate(table, input.ColumnMapping{})
	cfgProps, err := s.buildConfigureProps(r, session, uploadID, upload.Filename, validation, nil)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	renderTempl(w, r, http.StatusOK, views.ConfigureSection(cfgProps))
}

func (s *server) handleWorkspacePaste(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Invalid paste submission."))
		return
	}
	pasteText := strings.TrimSpace(r.FormValue("paste_data"))
	if pasteText == "" {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Please paste at least one MB or company name."))
		return
	}
	if len(pasteText) > maxUploadBytes {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Pasted input exceeds maximum size."))
		return
	}

	upload := &StagedUpload{
		OwnerUsername: session.Username,
		Filename:      "Pasted Input",
		SourceType:    "paste",
		RawBytes:      []byte(pasteText),
	}
	table, err := s.uploads.Parse(upload, "")
	if err != nil {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(fmt.Sprintf("Could not parse pasted input: %v", err)))
		return
	}

	uploadID := s.uploads.Put(upload)
	validation := input.Validate(table, input.ColumnMapping{})
	cfgProps, err := s.buildConfigureProps(r, session, uploadID, upload.Filename, validation, nil)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	renderTempl(w, r, http.StatusOK, views.ConfigureSection(cfgProps))
}

func (s *server) handleWorkspaceRemap(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid remap request", http.StatusBadRequest)
		return
	}

	uploadID := strings.TrimSpace(r.FormValue("upload_id"))
	upload, exists := s.uploads.Get(uploadID)
	if !exists {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Upload session expired. Please upload or paste your list again."))
		return
	}
	if !RequireOwner(w, session, upload.OwnerUsername) {
		return
	}

	sheet := strings.TrimSpace(r.FormValue("sheet"))
	table, err := s.uploads.Parse(upload, sheet)
	if err != nil {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(fmt.Sprintf("Could not parse sheet %q: %v", sheet, err)))
		return
	}

	prevSheet := strings.TrimSpace(r.FormValue("prev_sheet"))
	mbCol := r.FormValue("mb_column")
	nazivCol := r.FormValue("naziv_column")
	_, hasMB := r.Form["mb_column"]
	_, hasNaziv := r.Form["naziv_column"]
	explicit := hasMB || hasNaziv
	if (prevSheet != "" && sheet != prevSheet) ||
		(sheet != "" && ((mbCol != "" && !containsString(table.Headers, mbCol)) ||
			(nazivCol != "" && !containsString(table.Headers, nazivCol)))) {
		mbCol = ""
		nazivCol = ""
		explicit = false
	}

	validation := input.Validate(table, input.ColumnMapping{
		MBColumn:    mbCol,
		NazivColumn: nazivCol,
		Explicit:    explicit,
	})
	currency := normalizeCurrency(r.FormValue("currency"))
	forceFresh := parseBoolParam(r.FormValue("force_fresh"))
	categories := cleanNonEmptyStrings(r.Form["categories"])
	eta := estimateJobETA(r.Context(), s.deps.Store, s.deps.Config, validation, currency, categories, forceFresh)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = views.ValidationPreview(views.ValidationPreviewProps{
		UploadID:  upload.ID,
		Filename:  upload.Filename,
		Result:    validation,
		CSRFToken: CSRFTokenFromContext(r.Context()),
	}).Render(r.Context(), w)
	_ = views.ETABannerOOB(eta).Render(r.Context(), w)
}

func (s *server) handleWorkspaceETA(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid ETA request", http.StatusBadRequest)
		return
	}

	uploadID := strings.TrimSpace(r.FormValue("upload_id"))
	upload, exists := s.uploads.Get(uploadID)
	if !exists {
		http.NotFound(w, r)
		return
	}
	if !RequireOwner(w, session, upload.OwnerUsername) {
		return
	}

	sheet := strings.TrimSpace(r.FormValue("sheet"))
	table, err := s.uploads.Parse(upload, sheet)
	if err != nil {
		http.Error(w, "Failed to parse staged upload", http.StatusUnprocessableEntity)
		return
	}
	_, hasMB := r.Form["mb_column"]
	_, hasNaziv := r.Form["naziv_column"]
	validation := input.Validate(table, input.ColumnMapping{
		MBColumn:    r.FormValue("mb_column"),
		NazivColumn: r.FormValue("naziv_column"),
		Explicit:    hasMB || hasNaziv,
	})
	currency := normalizeCurrency(r.FormValue("currency"))
	forceFresh := parseBoolParam(r.FormValue("force_fresh"))
	categories := cleanNonEmptyStrings(r.Form["categories"])
	eta := estimateJobETA(r.Context(), s.deps.Store, s.deps.Config, validation, currency, categories, forceFresh)

	renderTempl(w, r, http.StatusOK, views.ETABanner(eta))
}

func (s *server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if s.deps.Manager == nil {
		http.Error(w, "Worker manager is not configured", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid job submission", http.StatusBadRequest)
		return
	}

	uploadID := strings.TrimSpace(r.FormValue("upload_id"))
	upload, exists := s.uploads.Get(uploadID)
	if !exists {
		msg := "Upload session expired. Please re-upload or paste your list."
		setToastTrigger(w, msg, "error")
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(msg))
		return
	}
	if !RequireOwner(w, session, upload.OwnerUsername) {
		return
	}

	sheet := strings.TrimSpace(r.FormValue("sheet"))
	table, err := s.uploads.Parse(upload, sheet)
	if err != nil {
		setToastTrigger(w, err.Error(), "error")
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(err.Error()))
		return
	}

	_, hasMBParam := r.Form["mb_column"]
	_, hasNazivParam := r.Form["naziv_column"]
	validation := input.Validate(table, input.ColumnMapping{
		MBColumn:    r.FormValue("mb_column"),
		NazivColumn: r.FormValue("naziv_column"),
		Explicit:    hasMBParam || hasNazivParam,
	})
	if !validation.IsValid || len(validation.Companies) == 0 {
		msg := "No valid companies found in input."
		if len(validation.Errors) > 0 {
			msg = strings.Join(validation.Errors, "; ")
		}
		setToastTrigger(w, msg, "error")
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(msg))
		return
	}

	years := parseYearSlice(r.Form["years"])
	if len(years) == 0 {
		setToastTrigger(w, "Select at least one year.", "error")
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Select at least one year."))
		return
	}
	categories := cleanNonEmptyStrings(r.Form["categories"])
	if len(categories) == 0 {
		setToastTrigger(w, "Select at least one metric category.", "error")
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Select at least one metric category."))
		return
	}

	smtpStatus := s.smtpStatus()
	emailEnabled := parseBoolParam(r.FormValue("email_enabled"))
	rawRecipients := strings.TrimSpace(r.FormValue("email_recipients"))
	var recipients []string
	if emailEnabled {
		if !smtpStatus.Ready {
			msg := "Email notifications are unavailable because SMTP is not configured properly on the server."
			if smtpStatus.Reason != "" {
				msg = fmt.Sprintf("Email notifications are unavailable: %s.", smtpStatus.Reason)
			}
			setToastTrigger(w, msg, "error")
			renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(msg))
			return
		}
		recipients, err = email.NormalizeRecipients([]string{rawRecipients})
		if err != nil || len(recipients) == 0 {
			msg := "Please enter at least one valid notification email address."
			if err != nil {
				msg = err.Error()
			}
			setToastTrigger(w, msg, "error")
			renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert(msg))
			return
		}
	} else if rawRecipients != "" && smtpStatus.Ready {
		if parsed, err := email.NormalizeRecipients([]string{rawRecipients}); err == nil {
			recipients = parsed
		}
	}

	deliveryEmails := append([]string(nil), recipients...)

	currency := normalizeCurrency(r.FormValue("currency"))
	job, err := s.deps.Manager.SubmitJob(r.Context(), worker.SubmitJobRequest{
		OwnerUsername: session.Username,
		Credentials: worker.Credentials{
			Username: session.Username,
			Password: session.Password,
		},
		DeliveryEmails:  deliveryEmails,
		SourceFilename:  upload.Filename,
		SourceType:      upload.SourceType,
		OriginalHeaders: validation.Headers,
		Companies:       validation.Companies,
		Config: domain.JobConfig{
			Currency:           currency,
			SelectedYears:      years,
			SelectedCategories: categories,
			EnrichOriginal:     parseBoolParam(r.FormValue("enrich_original")),
			IncludeDerived:     parseBoolParam(r.FormValue("include_derived")),
			ForceFresh:         parseBoolParam(r.FormValue("force_fresh")),
			EmailSettings: domain.EmailSettings{
				Enabled:    emailEnabled,
				OnSuccess:  parseBoolParam(r.FormValue("email_on_success")),
				OnFailure:  parseBoolParam(r.FormValue("email_on_failure")),
				OnCancel:   parseBoolParam(r.FormValue("email_on_cancel")),
				Recipients: recipients,
			},
		},
	})
	if err != nil {
		s.logger.ErrorContext(r.Context(), "submit job failed", "username", session.Username, "error", err)
		setToastTrigger(w, fmt.Sprintf("Failed to start job: %v", err), "error")
		http.Error(w, "Failed to start job", http.StatusInternalServerError)
		return
	}

	s.uploads.Delete(uploadID)
	redirectResponse(w, r, "/jobs/"+job.ID)
}

func (s *server) buildConfigureProps(
	r *http.Request,
	session crypto.SessionPayload,
	uploadID, filename string,
	validation *input.ValidationResult,
	cloneFrom *domain.Job,
) (views.ConfigureProps, error) {
	builtIn, userPresets, err := s.loadPresetVMs(r, session.Username)
	if err != nil {
		return views.ConfigureProps{}, err
	}

	availableYears := views.AvailableYears(time.Now())
	defaultYears := append([]int(nil), availableYears[:min(3, len(availableYears))]...)

	var defaultCategories []string
	if len(builtIn) > 0 {
		defaultCategories = append([]string(nil), builtIn[0].Categories...)
	}

	currency := domain.CurrencyEUR
	selectedYears := defaultYears
	selectedCategories := defaultCategories
	enrichOriginal := false
	includeDerived := len(selectedYears) >= 2
	includeDerivedTouched := false
	forceFresh := false
	emailEnabled := false
	emailRecipients := ""
	emailOnSuccess := true
	emailOnFailure := true
	emailOnCancel := false

	if cloneFrom != nil {
		currency = normalizeCurrency(cloneFrom.Currency)
		if len(cloneFrom.SelectedYears) > 0 {
			selectedYears = append([]int(nil), cloneFrom.SelectedYears...)
		}
		if len(cloneFrom.SelectedCategories) > 0 {
			selectedCategories = append([]string(nil), cloneFrom.SelectedCategories...)
		}
		enrichOriginal = cloneFrom.EnrichOriginal
		includeDerived = cloneFrom.IncludeDerived
		includeDerivedTouched = true
		forceFresh = cloneFrom.ForceFresh
		emailEnabled = cloneFrom.EmailSettings.Enabled
		emailOnSuccess = cloneFrom.EmailSettings.OnSuccess
		emailOnFailure = cloneFrom.EmailSettings.OnFailure
		emailOnCancel = cloneFrom.EmailSettings.OnCancel
		if len(cloneFrom.EmailSettings.Recipients) > 0 {
			emailRecipients = strings.Join(cloneFrom.EmailSettings.Recipients, ", ")
		} else if len(cloneFrom.DeliveryEmails) > 0 {
			emailRecipients = strings.Join(cloneFrom.DeliveryEmails, ", ")
		}
	}

	smtpStatus := s.smtpStatus()
	smtpReady := smtpStatus.Ready
	smtpUnavailableLabel := ""
	smtpUnavailableReason := ""
	if !smtpReady {
		emailEnabled = false
		if smtpStatus.Configured {
			smtpUnavailableLabel = "SMTP check failed"
			reason := strings.TrimSpace(smtpStatus.Reason)
			if reason == "" {
				reason = "SMTP server connection or authentication failed"
			}
			smtpUnavailableReason = "Unavailable — " + reason + ". Check server logs."
		} else {
			smtpUnavailableLabel = "SMTP unconfigured"
			smtpUnavailableReason = "Unavailable — SMTP server is not configured."
		}
	}
	eta := estimateJobETA(r.Context(), s.deps.Store, s.deps.Config, validation, currency, selectedCategories, forceFresh)
	csrf := CSRFTokenFromContext(r.Context())

	return views.ConfigureProps{
		Validation: views.ValidationPreviewProps{
			UploadID:  uploadID,
			Filename:  filename,
			Result:    validation,
			CSRFToken: csrf,
		},
		Presets: views.PresetBarProps{
			BuiltInPresets: builtIn,
			UserPresets:    userPresets,
			CSRFToken:      csrf,
			UploadID:       uploadID,
		},
		ETA:                   eta,
		SMTPConfigured:        smtpReady,
		SMTPUnavailableLabel:  smtpUnavailableLabel,
		SMTPUnavailableReason: smtpUnavailableReason,
		CSRFToken:             csrf,
		InitData: views.ConfigureInitData{
			UploadID:              uploadID,
			SelectedSheet:         validation.SelectedSheet,
			MBColumn:              validation.MBColumn,
			NazivColumn:           validation.NazivColumn,
			Currency:              currency,
			AvailableYears:        availableYears,
			SelectedYears:         selectedYears,
			SelectedCategories:    selectedCategories,
			Groups:                views.CatalogGroupVMs(),
			EnrichOriginal:        enrichOriginal,
			IncludeDerived:        includeDerived,
			IncludeDerivedTouched: includeDerivedTouched,
			ForceFresh:            forceFresh,
			EmailEnabled:          emailEnabled,
			EmailRecipients:       emailRecipients,
			EmailOnSuccess:        emailOnSuccess,
			EmailOnFailure:        emailOnFailure,
			EmailOnCancel:         emailOnCancel,
			SMTPConfigured:        smtpReady,
		},
	}, nil
}

func buildTabularDataFromJob(job *domain.Job, items []domain.JobItem) *input.TabularData {
	headers := append([]string(nil), job.OriginalHeaders...)
	if len(headers) == 0 {
		headers = []string{"MB", "Naziv"}
	}
	rows := make([]map[string]string, 0, len(items))
	for _, item := range items {
		row := make(map[string]string, len(headers))
		for _, h := range headers {
			if val, ok := item.OriginalRow[h]; ok {
				row[h] = val
			} else if strings.EqualFold(strings.TrimSpace(h), "mb") {
				row[h] = item.MB
			} else if strings.EqualFold(strings.TrimSpace(h), "naziv") {
				row[h] = item.Naziv
			} else {
				row[h] = ""
			}
		}
		rows = append(rows, row)
	}
	return &input.TabularData{
		Headers:    headers,
		Rows:       rows,
		Encoding:   "Cloned",
		SourceType: firstNonEmpty(job.SourceType, "csv"),
	}
}

func containsString(slice []string, target string) bool {
	for _, item := range slice {
		if item == target {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
