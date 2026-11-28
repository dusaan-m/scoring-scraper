package input

import "testing"

func TestParsePasteSingleColumnMBLists(t *testing.T) {
	for _, input := range []string{
		"00006666, 06186688, 06932517",
		"00006666\n06186688\n06932517",
		"00006666;06186688;06932517",
		"00006666, 06186688\n06932517",
	} {
		got, err := ParsePaste(input)
		if err != nil {
			t.Fatalf("ParsePaste(%q) error = %v", input, err)
		}
		if !equalStrings(got.Headers, []string{"MB"}) || len(got.Rows) != 3 {
			t.Errorf("ParsePaste(%q) = headers %q, %d rows", input, got.Headers, len(got.Rows))
		}
		if got.Rows[0]["MB"] != "00006666" {
			t.Errorf("first MB = %q, want leading zeros preserved", got.Rows[0]["MB"])
		}
		if got.Encoding != "UTF-8" || got.SourceType != "paste" {
			t.Errorf("metadata = (%q, %q)", got.Encoding, got.SourceType)
		}
	}
}

func TestParsePasteSingleColumnNamesAndMixedValues(t *testing.T) {
	got, err := ParsePaste("Hotel Mir\nPrivredni subjekt")
	if err != nil {
		t.Fatalf("ParsePaste(names) error = %v", err)
	}
	if !equalStrings(got.Headers, []string{"Naziv"}) || len(got.Rows) != 2 {
		t.Errorf("names result = headers %q, rows %#v", got.Headers, got.Rows)
	}

	got, err = ParsePaste("00006666\n06186688\nHotel Mir")
	if err != nil {
		t.Fatalf("ParsePaste(mixed) error = %v", err)
	}
	if !equalStrings(got.Headers, []string{"MB"}) {
		t.Errorf("mixed-value header = %q, want MB", got.Headers)
	}
}

func TestParsePasteTablesWithAndWithoutHeaders(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		headers []string
		mb      string
		naziv   string
	}{
		{
			name:    "tab with headers",
			input:   "MB\tNaziv\n00006666\tHotel Mir\n",
			headers: []string{"MB", "Naziv"}, mb: "00006666", naziv: "Hotel Mir",
		},
		{
			name:    "semicolon without headers, MB first",
			input:   "00006666;Hotel Mir\n00007777;Hotel Dunav",
			headers: []string{"MB", "Naziv"}, mb: "00006666", naziv: "Hotel Mir",
		},
		{
			name:    "comma without headers, MB second",
			input:   "Hotel Mir,00006666\nHotel Dunav,00007777",
			headers: []string{"Naziv", "MB"}, mb: "00006666", naziv: "Hotel Mir",
		},
		{
			name:    "single row table",
			input:   "00006666, Hotel Mir",
			headers: []string{"MB", "Naziv"}, mb: "00006666", naziv: "Hotel Mir",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParsePaste(test.input)
			if err != nil {
				t.Fatalf("ParsePaste() error = %v", err)
			}
			if !equalStrings(got.Headers, test.headers) {
				t.Fatalf("Headers = %q, want %q", got.Headers, test.headers)
			}
			if len(got.Rows) == 0 || got.Rows[0]["MB"] != test.mb ||
				got.Rows[0]["Naziv"] != test.naziv {
				t.Errorf("Rows = %#v", got.Rows)
			}
		})
	}
}

func TestParsePasteExcelQuotedMBAndEmpty(t *testing.T) {
	got, err := ParsePaste("=\"00006666\";Hotel Mir\n=\"00007777\";Hotel Dunav")
	if err != nil {
		t.Fatalf("ParsePaste() error = %v", err)
	}
	if got.Rows[0]["MB"] != `="00006666"` {
		t.Errorf("raw MB = %q, want Excel formula text preserved", got.Rows[0]["MB"])
	}
	if _, err := ParsePaste(" \n\t "); err == nil {
		t.Error("ParsePaste(empty) error = nil, want error")
	}
}
