package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestHubSubscribeFanOutAndSlowSubscriber(t *testing.T) {
	hub := NewHub(HubConfig{})
	hub.InitJob("job-1", domain.JobStatusRunning, 100, 100, 0, 0, 0, 0, 0)

	ch1, unsub1 := hub.Subscribe("job-1")
	ch2, unsub2 := hub.Subscribe("job-1")
	defer unsub2()

	// Unsubscribe must be idempotent and never cause send-on-closed panics.
	unsub1()
	unsub1()

	// Fill subscriber 2's buffer past capacity, then verify MarkTerminal still delivers status.
	for i := 0; i < defaultSubscriberBuffer+20; i++ {
		hub.Publish(Event{
			ProgressEvent: domain.ProgressEvent{
				Type:      EventTypeProgress,
				JobID:     "job-1",
				Processed: i + 1,
				Total:     100,
			},
		})
	}
	hub.MarkTerminal("job-1", domain.JobStatusCompleted, "all done")

	if _, ok := <-ch1; ok {
		t.Fatalf("expected unsubscribed channel ch1 to be closed")
	}

	var gotTerminal bool
	for {
		select {
		case ev, ok := <-ch2:
			if !ok {
				goto done
			}
			if ev.Type == EventTypeStatus && ev.Status == domain.JobStatusCompleted {
				gotTerminal = true
			}
		default:
			goto done
		}
	}
done:
	if !gotTerminal {
		t.Fatalf("slow subscriber did not receive terminal status event")
	}
}

func TestHubRollingSpeedPauseExclusionAndCheckpointResume(t *testing.T) {
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	fakeClock := func() time.Time { return now }

	hub := NewHub(HubConfig{Now: fakeClock})
	hub.InitJob("job-eta", domain.JobStatusQueued, 10, 10, 0, 0, 0, 0, 0)
	hub.MarkRunning("job-eta")

	hub.SetActiveCompany("job-eta", "mb:2", "Company B")
	hub.SetActiveCompany("job-eta", "mb:1", "Company A")

	snap, ok := hub.Snapshot("job-eta")
	if !ok {
		t.Fatalf("expected snapshot to exist")
	}
	if !reflect.DeepEqual(snap.ActiveCompanies, []string{"Company A", "Company B"}) {
		t.Fatalf("ActiveCompanies = %v, want sorted [Company A, Company B]", snap.ActiveCompanies)
	}

	// Process 2 items at 2s each.
	now = now.Add(2 * time.Second)
	hub.ClearActiveCompany("job-eta", "mb:1")
	hub.RecordItemDone("job-eta", ItemEvent{RowIndex: 1, MB: "1", Status: domain.JobItemStatusSuccess}, 1, 10, 1, 0, 0, 0)

	now = now.Add(2 * time.Second)
	hub.ClearActiveCompany("job-eta", "mb:2")
	hub.RecordItemDone("job-eta", ItemEvent{RowIndex: 2, MB: "2", Status: domain.JobItemStatusSuccess}, 2, 10, 2, 0, 0, 0)

	snap, _ = hub.Snapshot("job-eta")
	if math.Abs(snap.SecondsPerCompany-2.0) > 0.01 {
		t.Fatalf("SecondsPerCompany = %v, want 2.0", snap.SecondsPerCompany)
	}
	if math.Abs(snap.CompaniesPerMin-30.0) > 0.1 {
		t.Fatalf("CompaniesPerMin = %v, want 30.0", snap.CompaniesPerMin)
	}
	if snap.ETASeconds != 16 {
		t.Fatalf("ETASeconds = %d, want 16 (8 remaining * 2s)", snap.ETASeconds)
	}
	if math.Abs(snap.Percent-20.0) > 0.01 {
		t.Fatalf("Percent = %v, want 20.0", snap.Percent)
	}

	// Pause for 10 minutes; this time must NOT pollute speed or ETA.
	hub.MarkPaused("job-eta", "paused")
	now = now.Add(10 * time.Minute)
	hub.MarkRunning("job-eta")

	now = now.Add(2 * time.Second)
	hub.RecordItemDone("job-eta", ItemEvent{RowIndex: 3, MB: "3", Status: domain.JobItemStatusSuccess}, 3, 10, 3, 0, 0, 0)

	snap, _ = hub.Snapshot("job-eta")
	if math.Abs(snap.SecondsPerCompany-2.0) > 0.01 {
		t.Fatalf("SecondsPerCompany after 10m pause = %v, want 2.0", snap.SecondsPerCompany)
	}
	if snap.ETASeconds != 14 {
		t.Fatalf("ETASeconds after 10m pause = %d, want 14", snap.ETASeconds)
	}

	// Checkpoint resume starting at 50/100 must anchor speed at 50 processed.
	hub.InitJob("job-resume", domain.JobStatusInterrupted, 100, 100, 50, 50, 0, 0, 0)
	hub.MarkRunning("job-resume")
	now = now.Add(5 * time.Second)
	hub.RecordItemDone("job-resume", ItemEvent{RowIndex: 51, MB: "51", Status: domain.JobItemStatusSuccess}, 51, 100, 51, 0, 0, 0)

	resumeSnap, _ := hub.Snapshot("job-resume")
	if math.Abs(resumeSnap.SecondsPerCompany-5.0) > 0.01 {
		t.Fatalf("resumed SecondsPerCompany = %v, want 5.0 (delta over 1 item, not 51)", resumeSnap.SecondsPerCompany)
	}
	if resumeSnap.ETASeconds != 245 {
		t.Fatalf("resumed ETASeconds = %d, want 245 (49 remaining * 5s)", resumeSnap.ETASeconds)
	}
}

func TestHubRecentLogsRingBuffer(t *testing.T) {
	hub := NewHub(HubConfig{})
	for i := 0; i < defaultRecentLogsLimit+15; i++ {
		hub.PublishLog("job-logs", "info", string(rune('a'+i%26))+"-"+string(rune('0'+i%10)))
	}
	logs := hub.RecentLogs("job-logs")
	if len(logs) != defaultRecentLogsLimit {
		t.Fatalf("len(RecentLogs) = %d, want %d", len(logs), defaultRecentLogsLimit)
	}
}

func TestHubServeSSEStreamHeartbeatAndUnsubscribe(t *testing.T) {
	hub := NewHub(HubConfig{HeartbeatInterval: 25 * time.Millisecond})
	hub.InitJob("job-sse", domain.JobStatusRunning, 2, 2, 0, 0, 0, 0, 0)
	hub.MarkRunning("job-sse")

	var handlerDone atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.ServeSSE(w, r, "job-sse")
		handlerDone.Store(true)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if xab := resp.Header.Get("X-Accel-Buffering"); xab != "no" {
		t.Fatalf("X-Accel-Buffering = %q, want no", xab)
	}

	type sseFrame struct {
		comment string
		event   string
		data    string
	}
	frames := make(chan sseFrame, 32)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		var cur sseFrame
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if cur.comment != "" || cur.event != "" || cur.data != "" {
					frames <- cur
					cur = sseFrame{}
				}
				continue
			}
			switch {
			case strings.HasPrefix(line, ":"):
				cur.comment = strings.TrimSpace(line[1:])
			case strings.HasPrefix(line, "event:"):
				cur.event = strings.TrimSpace(line[len("event:"):])
			case strings.HasPrefix(line, "data:"):
				cur.data = strings.TrimSpace(line[len("data:"):])
			}
		}
		close(frames)
	}()

	// First frame should be initial snapshot.
	select {
	case frame := <-frames:
		if frame.event != EventTypeProgress {
			t.Fatalf("initial SSE event = %q, want %q", frame.event, EventTypeProgress)
		}
		var ev Event
		if err := json.Unmarshal([]byte(frame.data), &ev); err != nil {
			t.Fatalf("unmarshal initial SSE event: %v", err)
		}
		if ev.JobID != "job-sse" || ev.Total != 2 {
			t.Fatalf("unexpected initial SSE payload: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for initial SSE frame")
	}

	// Trigger live events and wait for item_done, progress, status, and keepalive comment.
	hub.RecordItemDone("job-sse", ItemEvent{RowIndex: 1, MB: "100", Status: domain.JobItemStatusSuccess}, 1, 2, 1, 0, 0, 0)
	hub.MarkTerminal("job-sse", domain.JobStatusCompleted, "done")

	var sawItemDone, sawProgress, sawStatus, sawKeepalive bool
	deadline := time.After(2 * time.Second)
	for !(sawItemDone && sawProgress && sawStatus && sawKeepalive) {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatalf("SSE stream closed prematurely")
			}
			if frame.comment == "keepalive" {
				sawKeepalive = true
				continue
			}
			var ev Event
			if err := json.Unmarshal([]byte(frame.data), &ev); err != nil {
				t.Fatalf("unmarshal SSE frame %q: %v", frame.data, err)
			}
			switch frame.event {
			case EventTypeItemDone:
				sawItemDone = ev.Item != nil && ev.Item.MB == "100"
			case EventTypeProgress:
				sawProgress = ev.Processed == 1
			case EventTypeStatus:
				sawStatus = ev.Status == domain.JobStatusCompleted
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SSE frames (itemDone=%v progress=%v status=%v keepalive=%v)",
				sawItemDone, sawProgress, sawStatus, sawKeepalive)
		}
	}

	cancel()
	waitDeadline := time.After(2 * time.Second)
	for !handlerDone.Load() {
		select {
		case <-waitDeadline:
			t.Fatalf("SSE handler did not exit after client cancellation")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}

type nonFlushingWriter struct {
	header http.Header
	code   int
	body   strings.Builder
}

func (w *nonFlushingWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *nonFlushingWriter) Write(p []byte) (int, error) {
	return w.body.Write(p)
}

func (w *nonFlushingWriter) WriteHeader(statusCode int) {
	w.code = statusCode
}

func TestHubServeSSERejectsNonFlusher(t *testing.T) {
	hub := NewHub(HubConfig{})
	w := &nonFlushingWriter{}
	r := httptest.NewRequest(http.MethodGet, "/jobs/j1/events", nil)
	hub.ServeSSE(w, r, "j1")
	if w.code != http.StatusInternalServerError {
		t.Fatalf("non-flusher status = %d, want 500", w.code)
	}
}

func TestHubCloseTerminatesSSEStreams(t *testing.T) {
	hub := NewHub(HubConfig{HeartbeatInterval: time.Hour})
	hub.InitJob("job-close", domain.JobStatusRunning, 5, 5, 0, 0, 0, 0, 0)

	handlerDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		hub.ServeSSE(w, r, "job-close")
	}))
	defer srv.Close()

	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Read at least one line to confirm the stream is active before closing hub.
	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() {
		t.Fatalf("expected initial SSE frame, err=%v", scanner.Err())
	}

	hub.Close()
	hub.Close() // idempotent

	select {
	case <-handlerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE handler did not exit after Hub.Close()")
	}
}
