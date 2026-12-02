package worker

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

const (
	EventTypeProgress = "progress"
	EventTypeItemDone = "item_done"
	EventTypeLog      = "log"
	EventTypeStatus   = "status"

	defaultHeartbeatInterval = 15 * time.Second
	defaultSubscriberBuffer  = 64
	defaultRollingWindow     = 20
	defaultRecentLogsLimit   = 50
)

// ItemEvent describes the outcome of a single processed company row.
type ItemEvent struct {
	RowIndex     int                  `json:"row_index"`
	MB           string               `json:"mb"`
	Naziv        string               `json:"naziv"`
	ResolvedName string               `json:"resolved_name,omitempty"`
	Status       domain.JobItemStatus `json:"status"`
	FromCache    bool                 `json:"from_cache"`
	DurationMS   int                  `json:"duration_ms"`
	ErrorMessage string               `json:"error_message,omitempty"`
}

// Event is emitted over SSE to dashboards watching a job.
type Event struct {
	domain.ProgressEvent
	UniqueCompanies   int        `json:"unique_companies,omitempty"`
	Percent           float64    `json:"percent"`
	CompaniesPerMin   float64    `json:"companies_per_min"`
	SecondsPerCompany float64    `json:"seconds_per_company"`
	ETASeconds        int64      `json:"eta_seconds"`
	ActiveCompanies   []string   `json:"active_companies,omitempty"`
	Item              *ItemEvent `json:"item,omitempty"`
	Level             string     `json:"level,omitempty"`
}

// HubConfig configures an SSE Hub.
type HubConfig struct {
	HeartbeatInterval time.Duration
	Now               func() time.Time
	Logger            *slog.Logger
}

type progressSample struct {
	activeElapsed time.Duration
	processed     int
}

type jobHubState struct {
	snapshot      Event
	active        map[string]string
	activeElapsed time.Duration
	runningSince  *time.Time
	samples       []progressSample
	recentLogs    []Event
}

func (s *jobHubState) elapsedActive(now time.Time) time.Duration {
	elapsed := s.activeElapsed
	if s.runningSince != nil {
		if d := now.Sub(*s.runningSince); d > 0 {
			elapsed += d
		}
	}
	return elapsed
}

func (s *jobHubState) pauseClock(now time.Time) {
	if s.runningSince != nil {
		if d := now.Sub(*s.runningSince); d > 0 {
			s.activeElapsed += d
		}
		s.runningSince = nil
	}
}

func (s *jobHubState) sortedActiveLabels() []string {
	if len(s.active) == 0 {
		return nil
	}
	labels := make([]string, 0, len(s.active))
	for _, label := range s.active {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	return labels
}

type subscriber struct {
	ch chan Event
}

// Hub manages SSE subscriptions, live job snapshots, and rolling server-side ETAs.
type Hub struct {
	heartbeatInterval time.Duration
	now               func() time.Time
	logger            *slog.Logger

	closeOnce sync.Once
	closed    chan struct{}

	mu   sync.Mutex
	jobs map[string]*jobHubState
	subs map[string]map[*subscriber]struct{}
}

// NewHub constructs an SSE Hub.
func NewHub(cfg HubConfig) *Hub {
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = defaultHeartbeatInterval
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Hub{
		heartbeatInterval: cfg.HeartbeatInterval,
		now:               cfg.Now,
		logger:            cfg.Logger,
		closed:            make(chan struct{}),
		jobs:              make(map[string]*jobHubState),
		subs:              make(map[string]map[*subscriber]struct{}),
	}
}

// Close terminates all active SSE streams and prevents new ones from blocking.
// Close is safe to call multiple times.
func (h *Hub) Close() {
	if h == nil || h.closed == nil {
		return
	}
	h.closeOnce.Do(func() {
		close(h.closed)
	})
}

// InitJob initializes or resets the progress snapshot for jobID.
func (h *Hub) InitJob(
	jobID string,
	status domain.JobStatus,
	total, uniqueCompanies, processed, success, failed, noData, cacheHits int,
) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	state := h.ensureJobLocked(jobID)
	eta := int64(-1)
	if status == domain.JobStatusCompleted || (total > 0 && processed >= total) {
		eta = 0
	}
	state.active = make(map[string]string)
	state.activeElapsed = 0
	state.runningSince = nil
	state.samples = nil
	state.snapshot = Event{
		ProgressEvent: domain.ProgressEvent{
			Type:      EventTypeProgress,
			JobID:     jobID,
			Status:    status,
			Processed: processed,
			Total:     total,
			Success:   success,
			Failed:    failed,
			NoData:    noData,
			CacheHits: cacheHits,
			Timestamp: now,
		},
		UniqueCompanies: uniqueCompanies,
		Percent:         computePercent(processed, total),
		ETASeconds:      eta,
	}
}

// MarkRunning starts or resumes the active elapsed clock and anchors the rolling window.
func (h *Hub) MarkRunning(jobID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	state := h.ensureJobLocked(jobID)
	if state.runningSince == nil {
		t := now
		state.runningSince = &t
	}
	state.snapshot.Status = domain.JobStatusRunning
	state.snapshot.Timestamp = now
	if len(state.samples) == 0 {
		state.samples = []progressSample{{
			activeElapsed: state.activeElapsed,
			processed:     state.snapshot.Processed,
		}}
	}
}

// MarkPaused stops the active clock while preserving elapsed work time and publishes a status event.
func (h *Hub) MarkPaused(jobID, message string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	state := h.ensureJobLocked(jobID)
	state.pauseClock(now)
	state.snapshot.Status = domain.JobStatusPaused
	state.snapshot.Message = message
	state.snapshot.Timestamp = now
	state.snapshot.ActiveCompanies = state.sortedActiveLabels()

	ev := cloneEvent(state.snapshot)
	ev.Type = EventTypeStatus
	h.broadcastLocked(ev)
}

// MarkTerminal ends active tracking for jobID, clears active companies, and publishes a status event.
func (h *Hub) MarkTerminal(jobID string, status domain.JobStatus, message string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	state := h.ensureJobLocked(jobID)
	state.pauseClock(now)
	clear(state.active)

	state.snapshot.Status = status
	state.snapshot.Message = message
	state.snapshot.Timestamp = now
	state.snapshot.ActiveCompanies = nil
	state.snapshot.Percent = computePercent(state.snapshot.Processed, state.snapshot.Total)
	if status == domain.JobStatusCompleted {
		state.snapshot.ETASeconds = 0
	} else {
		state.snapshot.ETASeconds = -1
	}

	ev := cloneEvent(state.snapshot)
	ev.Type = EventTypeStatus
	h.broadcastLocked(ev)
}

// SetActiveCompany records an in-flight company label and publishes a progress snapshot.
func (h *Hub) SetActiveCompany(jobID, key, label string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	state := h.ensureJobLocked(jobID)
	state.active[key] = label
	state.snapshot.Timestamp = now
	state.snapshot.ActiveCompanies = state.sortedActiveLabels()

	ev := cloneEvent(state.snapshot)
	ev.Type = EventTypeProgress
	h.broadcastLocked(ev)
}

// ClearActiveCompany removes an in-flight company key from the active set.
func (h *Hub) ClearActiveCompany(jobID, key string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	state, ok := h.jobs[jobID]
	if !ok {
		return
	}
	delete(state.active, key)
	state.snapshot.ActiveCompanies = state.sortedActiveLabels()
}

// RecordItemDone updates progress counts, rolling speed, and ETA, then emits item_done and progress events.
func (h *Hub) RecordItemDone(
	jobID string,
	item ItemEvent,
	processed, total, success, failed, noData, cacheHits int,
) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	state := h.ensureJobLocked(jobID)

	state.snapshot.Processed = processed
	state.snapshot.Total = total
	state.snapshot.Success = success
	state.snapshot.Failed = failed
	state.snapshot.NoData = noData
	state.snapshot.CacheHits = cacheHits
	state.snapshot.Percent = computePercent(processed, total)
	state.snapshot.ActiveCompanies = state.sortedActiveLabels()
	state.snapshot.Timestamp = now

	elapsed := state.elapsedActive(now)
	state.samples = append(state.samples, progressSample{
		activeElapsed: elapsed,
		processed:     processed,
	})
	if len(state.samples) > defaultRollingWindow+1 {
		state.samples = state.samples[len(state.samples)-(defaultRollingWindow+1):]
	}

	first := state.samples[0]
	last := state.samples[len(state.samples)-1]
	deltaItems := last.processed - first.processed
	deltaSec := (last.activeElapsed - first.activeElapsed).Seconds()
	if deltaItems > 0 && deltaSec >= 0.001 {
		secPerCo := deltaSec / float64(deltaItems)
		coPerMin := 60.0 / secPerCo
		remaining := max(0, total-processed)
		eta := int64(0)
		if remaining > 0 {
			eta = int64(math.Round(float64(remaining) * secPerCo))
		}
		state.snapshot.SecondsPerCompany = secPerCo
		state.snapshot.CompaniesPerMin = coPerMin
		state.snapshot.ETASeconds = eta
	} else {
		state.snapshot.SecondsPerCompany = 0
		state.snapshot.CompaniesPerMin = 0
		if total > 0 && processed >= total {
			state.snapshot.ETASeconds = 0
		} else {
			state.snapshot.ETASeconds = -1
		}
	}

	itemCopy := item
	itemEv := cloneEvent(state.snapshot)
	itemEv.Type = EventTypeItemDone
	itemEv.Item = &itemCopy
	h.broadcastLocked(itemEv)

	progressEv := cloneEvent(state.snapshot)
	progressEv.Type = EventTypeProgress
	h.broadcastLocked(progressEv)
}

// PublishLog records and broadcasts a log entry for jobID.
func (h *Hub) PublishLog(jobID, level, message string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	state := h.ensureJobLocked(jobID)
	ev := cloneEvent(state.snapshot)
	ev.Type = EventTypeLog
	ev.Level = level
	ev.Message = message
	ev.Timestamp = now

	state.recentLogs = append(state.recentLogs, ev)
	if len(state.recentLogs) > defaultRecentLogsLimit {
		state.recentLogs = state.recentLogs[len(state.recentLogs)-defaultRecentLogsLimit:]
	}
	h.broadcastLocked(ev)
}

// PublishStatus updates the snapshot status and broadcasts a status event.
func (h *Hub) PublishStatus(jobID string, status domain.JobStatus, message string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	state := h.ensureJobLocked(jobID)
	state.snapshot.Status = status
	state.snapshot.Message = message
	state.snapshot.Timestamp = now

	ev := cloneEvent(state.snapshot)
	ev.Type = EventTypeStatus
	h.broadcastLocked(ev)
}

// Publish broadcasts an arbitrary event to subscribers of event.JobID without blocking.
func (h *Hub) Publish(event Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if event.Timestamp.IsZero() {
		event.Timestamp = h.now().UTC()
	}
	h.broadcastLocked(cloneEvent(event))
}

// Snapshot returns a copy of the current snapshot for jobID, if tracked.
func (h *Hub) Snapshot(jobID string) (Event, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	state, ok := h.jobs[jobID]
	if !ok {
		return Event{}, false
	}
	return cloneEvent(state.snapshot), true
}

// RecentLogs returns recent log events recorded for jobID.
func (h *Hub) RecentLogs(jobID string) []Event {
	h.mu.Lock()
	defer h.mu.Unlock()

	state, ok := h.jobs[jobID]
	if !ok || len(state.recentLogs) == 0 {
		return nil
	}
	out := make([]Event, len(state.recentLogs))
	for i, ev := range state.recentLogs {
		out[i] = cloneEvent(ev)
	}
	return out
}

// Subscribe registers a listener channel for jobID and returns an idempotent unsubscribe function.
func (h *Hub) Subscribe(jobID string) (<-chan Event, func()) {
	sub := &subscriber{ch: make(chan Event, defaultSubscriberBuffer)}

	h.mu.Lock()
	if h.subs[jobID] == nil {
		h.subs[jobID] = make(map[*subscriber]struct{})
	}
	h.subs[jobID][sub] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if subs := h.subs[jobID]; subs != nil {
				delete(subs, sub)
				if len(subs) == 0 {
					delete(h.subs, jobID)
				}
			}
			close(sub.ch)
			h.mu.Unlock()
		})
	}
	return sub.ch, unsubscribe
}

// ServeSSE streams live job events and periodic keepalive heartbeats over Server-Sent Events.
func (h *Hub) ServeSSE(w http.ResponseWriter, r *http.Request, jobID string) {
	if h.closed != nil {
		select {
		case <-h.closed:
			return
		default:
		}
	}

	events, unsubscribe := h.Subscribe(jobID)
	defer unsubscribe()

	snap, hasSnap := h.Snapshot(jobID)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)
	if err := rc.Flush(); err != nil {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	if hasSnap {
		if err := writeSSEEvent(w, snap); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}

	ticker := time.NewTicker(h.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-h.closed:
			return
		case <-r.Context().Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			if err := writeSSEEvent(w, ev); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}

func writeSSEEvent(w http.ResponseWriter, ev Event) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	eventType := ev.Type
	if eventType == "" {
		eventType = EventTypeProgress
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, payload)
	return err
}

func (h *Hub) ensureJobLocked(jobID string) *jobHubState {
	state, ok := h.jobs[jobID]
	if !ok {
		state = &jobHubState{
			active: make(map[string]string),
		}
		h.jobs[jobID] = state
	}
	return state
}

func (h *Hub) broadcastLocked(ev Event) {
	subs := h.subs[ev.JobID]
	for sub := range subs {
		select {
		case sub.ch <- ev:
		default:
			// Never lose terminal/status updates even when a subscriber's buffer is saturated.
			if ev.Type == EventTypeStatus {
				select {
				case <-sub.ch:
				default:
				}
				select {
				case sub.ch <- ev:
				default:
				}
			}
		}
	}
}

func cloneEvent(ev Event) Event {
	out := ev
	if ev.ActiveCompanies != nil {
		out.ActiveCompanies = append([]string(nil), ev.ActiveCompanies...)
	}
	if ev.Item != nil {
		itemCopy := *ev.Item
		out.Item = &itemCopy
	}
	return out
}

func computePercent(processed, total int) float64 {
	if total <= 0 {
		return 0
	}
	pct := float64(processed) / float64(total) * 100.0
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}
