package input

import "testing"

func TestCleanExcelValue(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "plain value", raw: "  Beograd  ", want: "Beograd"},
		{name: "single formula quote layer", raw: `="00006666"`, want: "00006666"},
		{name: "triple quote layer", raw: `="""00006666"""`, want: "00006666"},
		{name: "doubled quote layer", raw: `=""00006666""`, want: "00006666"},
		{name: "whitespace around formula", raw: " \t= \" 00006666 \" \n", want: "00006666"},
		{name: "nested equals and quotes", raw: ` = =""value"" `, want: "value"},
		{name: "empty formula", raw: `=""`, want: ""},
		{name: "empty after trimming", raw: " \u00a0\t", want: ""},
		{name: "unmatched quote preserved", raw: `"value`, want: `"value`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := CleanExcelValue(test.raw); got != test.want {
				t.Errorf("CleanExcelValue(%q) = %q, want %q", test.raw, got, test.want)
			}
		})
	}
}

func TestNormalizeMB(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{raw: "00006666", want: "00006666"},
		{raw: `="00006666"`, want: "00006666"},
		{raw: " 00 006\u00a0666 ", want: "00006666"},
		{raw: "12345678.0", want: "12345678"},
		{raw: "00006666.0", want: "00006666"},
		{raw: "00006666.00", want: "00006666.00"},
		{raw: "-123.0", want: "-123.0"},
		{raw: "12A.0", want: "12A.0"},
		{raw: "", want: ""},
	}
	for _, test := range tests {
		if got := NormalizeMB(test.raw); got != test.want {
			t.Errorf("NormalizeMB(%q) = %q, want %q", test.raw, got, test.want)
		}
	}
}

func TestNormalizeNaziv(t *testing.T) {
	if got, want := NormalizeNaziv("  Acme\u00a0\t  d.o.o. \n Serbia "), "Acme d.o.o. Serbia"; got != want {
		t.Errorf("NormalizeNaziv() = %q, want %q", got, want)
	}
	if got := NormalizeNaziv(`="  Acme   d.o.o.  "`); got != "Acme d.o.o." {
		t.Errorf("NormalizeNaziv() with formula = %q, want %q", got, "Acme d.o.o.")
	}
}

func TestCanonicalDedupKey(t *testing.T) {
	tests := []struct {
		mb, naziv string
		wantKey   string
		wantType  string
	}{
		{mb: `="00006666"`, naziv: "Ignored Name", wantKey: "00006666", wantType: "mb"},
		{naziv: "  ŽUTA\u00a0 kuća ", wantKey: "žuta kuća", wantType: "naziv"},
		{mb: " \u00a0 ", naziv: " \t ", wantKey: "", wantType: ""},
	}
	for _, test := range tests {
		gotKey, gotType := CanonicalDedupKey(test.mb, test.naziv)
		if gotKey != test.wantKey || gotType != test.wantType {
			t.Errorf("CanonicalDedupKey(%q, %q) = (%q, %q), want (%q, %q)",
				test.mb, test.naziv, gotKey, gotType, test.wantKey, test.wantType)
		}
	}
}
