package web

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/input"
	"github.com/google/uuid"
)

const (
	maxUploadBytes   = 25 << 20
	stagedUploadTTL  = 2 * time.Hour
	maxStagedUploads = 200
)

type StagedUpload struct {
	ID            string
	OwnerUsername string
	Filename      string
	SourceType    string
	RawBytes      []byte
	ClonedTable   *input.TabularData
	CreatedAt     time.Time
}

type stagedUploadStore struct {
	mu      sync.Mutex
	entries map[string]*StagedUpload
	now     func() time.Time
}

func newStagedUploadStore() *stagedUploadStore {
	return &stagedUploadStore{
		entries: make(map[string]*StagedUpload),
		now:     time.Now,
	}
}

func (s *stagedUploadStore) Put(upload *StagedUpload) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	s.evictExpiredLocked(now)
	for len(s.entries) >= maxStagedUploads {
		s.evictOldestLocked()
	}

	if upload.ID == "" {
		upload.ID = uuid.NewString()
	}
	upload.OwnerUsername = strings.ToLower(strings.TrimSpace(upload.OwnerUsername))
	upload.CreatedAt = now
	s.entries[upload.ID] = upload
	return upload.ID
}

func (s *stagedUploadStore) Get(id string) (*StagedUpload, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	upload, ok := s.entries[id]
	if !ok {
		return nil, false
	}
	if s.now().UTC().Sub(upload.CreatedAt) > stagedUploadTTL {
		delete(s.entries, id)
		return nil, false
	}
	return upload, true
}

func (s *stagedUploadStore) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, id)
}

func (s *stagedUploadStore) Parse(upload *StagedUpload, sheetName string) (*input.TabularData, error) {
	if upload == nil {
		return nil, fmt.Errorf("staged upload not found")
	}
	if upload.ClonedTable != nil {
		return cloneTabularData(upload.ClonedTable), nil
	}
	switch strings.ToLower(strings.TrimSpace(upload.SourceType)) {
	case "xlsx":
		return input.ParseXLSX(upload.RawBytes, sheetName)
	case "csv":
		return input.ParseCSV(upload.RawBytes)
	case "paste":
		return input.ParsePaste(string(upload.RawBytes))
	default:
		return nil, fmt.Errorf("unsupported upload source type %q", upload.SourceType)
	}
}

func (s *stagedUploadStore) evictExpiredLocked(now time.Time) {
	for id, entry := range s.entries {
		if now.Sub(entry.CreatedAt) > stagedUploadTTL {
			delete(s.entries, id)
		}
	}
}

func (s *stagedUploadStore) evictOldestLocked() {
	var oldestID string
	var oldestTime time.Time
	for id, entry := range s.entries {
		if oldestID == "" || entry.CreatedAt.Before(oldestTime) {
			oldestID = id
			oldestTime = entry.CreatedAt
		}
	}
	if oldestID != "" {
		delete(s.entries, oldestID)
	}
}

func cloneTabularData(src *input.TabularData) *input.TabularData {
	if src == nil {
		return nil
	}
	rows := make([]map[string]string, len(src.Rows))
	for i, row := range src.Rows {
		copied := make(map[string]string, len(row))
		for k, v := range row {
			copied[k] = v
		}
		rows[i] = copied
	}
	return &input.TabularData{
		Headers:       append([]string(nil), src.Headers...),
		Rows:          rows,
		Encoding:      src.Encoding,
		Separator:     src.Separator,
		SheetNames:    append([]string(nil), src.SheetNames...),
		SelectedSheet: src.SelectedSheet,
		SourceType:    src.SourceType,
	}
}
