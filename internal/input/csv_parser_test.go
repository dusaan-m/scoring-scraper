package input

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseCSVSeparatorHintAndHeaders(t *testing.T) {
	got, err := ParseCSV([]byte("\nSeP=;\n MB ;Naziv;Opština\n00006666;Hotel Mir;Beograd\n\n"))
	if err != nil {
		t.Fatalf("ParseCSV() error = %v", err)
	}
	if got.Separator != ";" || got.SourceType != "csv" || got.Encoding != "UTF-8" {
		t.Errorf("metadata = (%q, %q, %q), want (\";\", \"csv\", \"UTF-8\")",
			got.Separator, got.SourceType, got.Encoding)
	}
	wantHeaders := []string{"MB", "Naziv", "Opština"}
	if !equalStrings(got.Headers, wantHeaders) {
		t.Fatalf("Headers = %q, want %q", got.Headers, wantHeaders)
	}
	if len(got.Rows) != 1 || got.Rows[0]["MB"] != "00006666" ||
		got.Rows[0]["Naziv"] != "Hotel Mir" || got.Rows[0]["Opština"] != "Beograd" {
		t.Errorf("Rows = %#v, want one complete data row", got.Rows)
	}
}

func TestParseCSVTabSeparatorHint(t *testing.T) {
	got, err := ParseCSV([]byte("sep=\t\nA\tB\none\ttwo\n"))
	if err != nil {
		t.Fatalf("ParseCSV() error = %v", err)
	}
	if got.Separator != "\t" || len(got.Headers) != 2 || len(got.Rows) != 1 {
		t.Errorf("ParseCSV() got separator %q, headers %q, rows %#v",
			got.Separator, got.Headers, got.Rows)
	}
}

func TestParseCSVDetectsDelimitersAndPreservesColumns(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		separator string
	}{
		{name: "comma", input: "MB,Naziv\n00006666,Hotel Mir\n00007777,Hotel Dunav", separator: ","},
		{name: "semicolon", input: "MB;Naziv\n00006666;Hotel Mir\n00007777;Hotel Dunav", separator: ";"},
		{name: "tab", input: "MB\tNaziv\n00006666\tHotel Mir\n00007777\tHotel Dunav", separator: "\t"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParseCSV([]byte(test.input))
			if err != nil {
				t.Fatalf("ParseCSV() error = %v", err)
			}
			if got.Separator != test.separator || len(got.Rows) != 2 {
				t.Errorf("separator/rows = (%q, %d), want (%q, 2)",
					got.Separator, len(got.Rows), test.separator)
			}
		})
	}

	got, err := ParseCSV([]byte("A,A,\nfirst,second,third\nwide,row,has,extra\n"))
	if err != nil {
		t.Fatalf("ParseCSV() ragged input error = %v", err)
	}
	wantHeaders := []string{"A", "A_2", "Column3", "Column4"}
	if !equalStrings(got.Headers, wantHeaders) {
		t.Fatalf("ragged headers = %q, want %q", got.Headers, wantHeaders)
	}
	if got.Rows[1]["Column4"] != "extra" {
		t.Errorf("extra column was not preserved: %#v", got.Rows[1])
	}
}

func TestParseCSVEmptyAndQuotedValues(t *testing.T) {
	got, err := ParseCSV([]byte("MB,Naziv\n=\"00006666\",\"Hotel, Mir\"\n,,\n"))
	if err != nil {
		t.Fatalf("ParseCSV() error = %v", err)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("Rows has %d entries, want 1: %#v", len(got.Rows), got.Rows)
	}
	if got.Rows[0]["MB"] != `="00006666"` {
		t.Errorf("raw MB = %q, want Excel formula text preserved", got.Rows[0]["MB"])
	}
}

func TestParseCSVExampleFixture(t *testing.T) {
	path := filepath.Join("testdata", "Pretraga_8.7.2025._12_09.csv")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			t.Skipf("requested example fixture is unavailable: %s", path)
		}
		t.Fatalf("read fixture: %v", err)
	}
	got, err := ParseCSV(data)
	if err != nil {
		t.Fatalf("ParseCSV(fixture) error = %v", err)
	}
	if got.Separator != "," {
		t.Errorf("Separator = %q, want comma", got.Separator)
	}
	if len(got.Rows) != 131 {
		t.Fatalf("got %d data rows, want 131", len(got.Rows))
	}
	if !containsString(got.Headers, "Opština") {
		t.Errorf("Headers %q do not contain Opština", got.Headers)
	}
	foundRawMB := false
	for _, value := range got.Rows[0] {
		foundRawMB = foundRawMB || value == `="00006666"`
	}
	if !foundRawMB {
		t.Errorf("first row %q does not preserve raw Excel-quoted MB", got.Rows[0])
	}
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
