package store

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

func normalizeOwner(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func jsonValue(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC()
}

func scannedTime(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	result := value.Time.UTC()
	return &result
}
