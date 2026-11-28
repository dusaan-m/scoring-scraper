package input

import (
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestParseXLSXSelectsFirstNonEmptySheet(t *testing.T) {
	data := makeXLSX(t)
	names, err := ListXLSXSheets(data)
	if err != nil {
		t.Fatalf("ListXLSXSheets() error = %v", err)
	}
	if !containsString(names, "Data") {
		t.Fatalf("sheet names %q do not include Data", names)
	}

	got, err := ParseXLSX(data, "")
	if err != nil {
		t.Fatalf("ParseXLSX() error = %v", err)
	}
	if got.SelectedSheet != "Data" || got.Encoding != "XLSX" || got.SourceType != "xlsx" {
		t.Errorf("metadata = (%q, %q, %q)", got.SelectedSheet, got.Encoding, got.SourceType)
	}
	if len(got.Rows) != 1 || got.Rows[0]["MB"] != "00006666" ||
		got.Rows[0]["Naziv"] != "Hotel Mir" {
		t.Errorf("Rows = %#v, want text MB and company name", got.Rows)
	}
	if !equalStrings(got.Headers, []string{"MB", "Naziv"}) {
		t.Errorf("Headers = %q", got.Headers)
	}
}

func TestParseXLSXExplicitSheetAndErrors(t *testing.T) {
	data := makeXLSX(t)
	got, err := ParseXLSX(data, "Data")
	if err != nil {
		t.Fatalf("ParseXLSX(Data) error = %v", err)
	}
	if got.SelectedSheet != "Data" {
		t.Errorf("SelectedSheet = %q, want Data", got.SelectedSheet)
	}
	if _, err := ParseXLSX(data, "missing"); err == nil {
		t.Error("ParseXLSX(missing) error = nil, want error")
	}
	if _, err := ListXLSXSheets([]byte("not an XLSX")); err == nil {
		t.Error("ListXLSXSheets(invalid) error = nil, want error")
	}
}

func makeXLSX(t *testing.T) []byte {
	t.Helper()
	workbook := excelize.NewFile()
	t.Cleanup(func() {
		if err := workbook.Close(); err != nil {
			t.Errorf("close workbook: %v", err)
		}
	})
	if _, err := workbook.NewSheet("Data"); err != nil {
		t.Fatalf("create Data sheet: %v", err)
	}
	for cell, value := range map[string]string{
		"A1": "MB",
		"B1": "Naziv",
		"A2": "00006666",
		"B2": "Hotel Mir",
	} {
		if err := workbook.SetCellValue("Data", cell, value); err != nil {
			t.Fatalf("set %s: %v", cell, err)
		}
	}
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook: %v", err)
	}
	return buffer.Bytes()
}
