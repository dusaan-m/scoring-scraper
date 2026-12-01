package web

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web/views"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *server) handleListPresets(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	builtIn, userPresets, err := s.loadPresetVMs(r, session.Username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"built_in": builtIn,
		"user":     userPresets,
	})
}

func (s *server) handleCreatePreset(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid preset payload", http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "Preset name is required", http.StatusUnprocessableEntity)
		return
	}
	if len(name) > 80 {
		name = name[:80]
	}

	currency := normalizeCurrency(r.FormValue("currency"))
	years := parseYearSlice(r.Form["years"])
	categories := cleanNonEmptyStrings(r.Form["categories"])
	if len(categories) == 0 {
		http.Error(w, "Select at least one metric category before saving a preset", http.StatusUnprocessableEntity)
		return
	}

	preset := &domain.Preset{
		ID:             uuid.NewString(),
		OwnerUsername:  session.Username,
		Name:           name,
		Currency:       currency,
		Years:          years,
		Categories:     categories,
		EnrichOriginal: parseBoolParam(r.FormValue("enrich_original")),
		IncludeDerived: parseBoolParam(r.FormValue("include_derived")),
	}
	if err := s.deps.Store.CreatePreset(r.Context(), preset); err != nil {
		s.logger.ErrorContext(r.Context(), "create preset failed", "error", err)
		http.Error(w, "Failed to save preset", http.StatusInternalServerError)
		return
	}

	uploadID := strings.TrimSpace(r.FormValue("upload_id"))
	builtIn, userPresets, err := s.loadPresetVMs(r, session.Username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	setToastTrigger(w, "Saved preset: "+preset.Name, "success")
	renderTempl(w, r, http.StatusOK, views.PresetBar(views.PresetBarProps{
		BuiltInPresets: builtIn,
		UserPresets:    userPresets,
		CSRFToken:      CSRFTokenFromContext(r.Context()),
		UploadID:       uploadID,
	}))
}

func (s *server) handleDeletePreset(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	presetID := chi.URLParam(r, "id")
	preset, err := s.deps.Store.GetPresetByID(r.Context(), presetID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !RequireOwner(w, session, preset.OwnerUsername) {
		return
	}
	if err := s.deps.Store.DeletePreset(r.Context(), presetID, session.Username); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	uploadID := strings.TrimSpace(r.URL.Query().Get("upload_id"))
	builtIn, userPresets, err := s.loadPresetVMs(r, session.Username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	setToastTrigger(w, "Deleted preset: "+preset.Name, "info")
	renderTempl(w, r, http.StatusOK, views.PresetBar(views.PresetBarProps{
		BuiltInPresets: builtIn,
		UserPresets:    userPresets,
		CSRFToken:      CSRFTokenFromContext(r.Context()),
		UploadID:       uploadID,
	}))
}

func (s *server) loadPresetVMs(r *http.Request, owner string) (builtIn, user []views.PresetVM, err error) {
	for _, p := range domain.BuiltInPresets() {
		builtIn = append(builtIn, views.PresetToVM(p))
	}
	if s.deps.Store == nil {
		return builtIn, nil, nil
	}
	saved, err := s.deps.Store.ListPresetsByOwner(r.Context(), owner)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range saved {
		user = append(user, views.PresetToVM(p))
	}
	return builtIn, user, nil
}

func normalizeCurrency(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case domain.CurrencyRSD:
		return domain.CurrencyRSD
	case domain.CurrencyUSD:
		return domain.CurrencyUSD
	default:
		return domain.CurrencyEUR
	}
}

func parseYearSlice(raw []string) []int {
	seen := make(map[int]bool, len(raw))
	years := make([]int, 0, len(raw))
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			y, err := strconv.Atoi(part)
			if err != nil || y < 1990 || y > 2100 || seen[y] {
				continue
			}
			seen[y] = true
			years = append(years, y)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(years)))
	return years
}

func cleanNonEmptyStrings(raw []string) []string {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}
