package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenConfiguresPragmasOnConnections(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nested", "scoring.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	conn, err := store.DB().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	tests := []struct {
		name string
		want int
	}{
		{name: "synchronous", want: 1},
		{name: "foreign_keys", want: 1},
		{name: "busy_timeout", want: 5000},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var got int
			if err := conn.QueryRowContext(context.Background(), "PRAGMA "+test.name).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("PRAGMA %s = %d, want %d", test.name, got, test.want)
			}
		})
	}

	var journalMode string
	if err := conn.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("PRAGMA journal_mode = %q, want WAL", journalMode)
	}

	secondConn, err := store.DB().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer secondConn.Close()
	for _, pragma := range []struct {
		name string
		want int
	}{
		{name: "synchronous", want: 1},
		{name: "foreign_keys", want: 1},
		{name: "busy_timeout", want: 5000},
	} {
		var got int
		if err := secondConn.QueryRowContext(context.Background(), "PRAGMA "+pragma.name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != pragma.want {
			t.Fatalf("second connection PRAGMA %s = %d, want %d", pragma.name, got, pragma.want)
		}
	}
	if err := secondConn.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("second connection PRAGMA journal_mode = %q, want WAL", journalMode)
	}
}

func TestMigrationsAreIdempotentOnReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "scoring.db")

	first, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	var count int
	if err := second.DB().QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("schema migration count = %d, want 1", count)
	}

	var indexCount int
	if err := second.DB().QueryRow(`
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index' AND name LIKE 'idx_%'
	`).Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 5 {
		t.Fatalf("application index count = %d, want 5", indexCount)
	}
}

func TestSchemaTablesAndNoPasswordColumns(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "scoring.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	rows, err := store.DB().Query(`
		SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		ORDER BY name
	`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	for _, expected := range []string{"company_cache", "job_items", "jobs", "schema_migrations", "user_presets"} {
		if !contains(tables, expected) {
			t.Errorf("table %q does not exist", expected)
		}
	}

	for _, table := range tables {
		columns, err := store.DB().Query("PRAGMA table_info(" + quoteIdentifier(table) + ")")
		if err != nil {
			t.Fatal(err)
		}
		for columns.Next() {
			var cid, notNull, primaryKey int
			var name, columnType string
			var defaultValue sql.NullString
			if err := columns.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				columns.Close()
				t.Fatal(err)
			}
			if strings.Contains(strings.ToLower(name), "password") {
				t.Errorf("table %q has password column %q", table, name)
			}
		}
		if err := columns.Err(); err != nil {
			columns.Close()
			t.Fatal(err)
		}
		columns.Close()
	}
}

func TestDeletingJobCascadesToItems(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "scoring.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_, err = store.DB().Exec(`
		INSERT INTO jobs (id, owner_username, status, created_at, updated_at)
		VALUES ('job-1', 'user', 'queued', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
	`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`
		INSERT INTO job_items (job_id, row_index, status) VALUES ('job-1', 0, 'pending')
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec("DELETE FROM jobs WHERE id = 'job-1'"); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := store.DB().QueryRow("SELECT COUNT(*) FROM job_items").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("job_items count after parent deletion = %d, want 0", count)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func quoteIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}
