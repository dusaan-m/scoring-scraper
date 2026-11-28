package export

import (
	"math"
	"testing"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestParseNumber(t *testing.T) {
	tests := []struct {
		raw        string
		value      float64
		excelValue float64
		percent    bool
		integer    bool
		format     domain.ValueFormat
		valid      bool
	}{
		{raw: "160.536,00", value: 160536, excelValue: 160536, integer: true, format: domain.FormatCurrency, valid: true},
		{raw: "53457,00", value: 53457, excelValue: 53457, integer: true, format: domain.FormatCurrency, valid: true},
		{raw: "-5,4%", value: -5.4, excelValue: -0.054, percent: true, format: domain.FormatPercent, valid: true},
		{raw: "48,62%", value: 48.62, excelValue: 0.4862, percent: true, format: domain.FormatPercent, valid: true},
		{raw: "1.234.567", value: 1234567, excelValue: 1234567, integer: true, format: domain.FormatInteger, valid: true},
		{raw: "0,23", value: 0.23, excelValue: 0.23, format: domain.FormatCurrency, valid: true},
		{raw: "-0,03", value: -0.03, excelValue: -0.03, format: domain.FormatCurrency, valid: true},
		{raw: "12.5", value: 12.5, excelValue: 12.5, format: domain.FormatRatio, valid: true},
		{raw: "166", value: 166, excelValue: 166, integer: true, format: domain.FormatInteger, valid: true},
		{raw: "+1 234,50", value: 1234.5, excelValue: 1234.5, format: domain.FormatCurrency, valid: true},
		{raw: "1 234,5", value: 1234.5, excelValue: 1234.5, format: domain.FormatCurrency, valid: true},
		{raw: "0,00", value: 0, excelValue: 0, integer: true, format: domain.FormatCurrency, valid: true},
		{raw: "  +12  ", value: 12, excelValue: 12, integer: true, format: domain.FormatInteger, valid: true},
		{raw: "", valid: false},
		{raw: "/", valid: false},
		{raw: "-", valid: false},
		{raw: "N/A", valid: false},
		{raw: "CCC", valid: false},
		{raw: "VELIKO", valid: false},
		{raw: "1,2,3", valid: false},
	}

	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got := ParseNumber(tt.raw)
			if got.Valid != tt.valid {
				t.Fatalf("Valid = %v, want %v", got.Valid, tt.valid)
			}
			if !tt.valid {
				return
			}
			if math.Abs(got.Value-tt.value) > 1e-12 || math.Abs(got.ExcelValue-tt.excelValue) > 1e-12 {
				t.Errorf("values = (%v, %v), want (%v, %v)", got.Value, got.ExcelValue, tt.value, tt.excelValue)
			}
			if got.IsPercent != tt.percent || got.IsInteger != tt.integer || got.FormatHint != tt.format {
				t.Errorf("classification = (percent %v, integer %v, format %q), want (%v, %v, %q)",
					got.IsPercent, got.IsInteger, got.FormatHint, tt.percent, tt.integer, tt.format)
			}
		})
	}
}

func TestExcelNumberFormat(t *testing.T) {
	tests := []struct {
		format domain.ValueFormat
		want   string
	}{
		{domain.FormatCurrency, "#,##0.00"},
		{domain.FormatPercent, "0.0%"},
		{domain.FormatRatio, "0.00"},
		{domain.FormatInteger, "#,##0"},
		{domain.FormatText, "@"},
		{domain.ValueFormat("unknown"), "#,##0.00"},
	}
	for _, tt := range tests {
		if got := ExcelNumberFormat(tt.format); got != tt.want {
			t.Errorf("ExcelNumberFormat(%q) = %q, want %q", tt.format, got, tt.want)
		}
	}
}

func TestExcelCellValue(t *testing.T) {
	numeric := 1234.5
	nan := math.NaN()
	infinity := math.Inf(1)
	tests := []struct {
		name       string
		raw        string
		numeric    *float64
		target     domain.ValueFormat
		wantValue  any
		wantFormat domain.ValueFormat
		wantOK     bool
	}{
		{name: "inferred currency", raw: "1.234,50", wantValue: 1234.5, wantFormat: domain.FormatCurrency, wantOK: true},
		{name: "inferred percent", raw: "48,62%", wantValue: 0.4862, wantFormat: domain.FormatPercent, wantOK: true},
		{name: "fractional percent input", raw: "0,25", target: domain.FormatPercent, wantValue: 0.25, wantFormat: domain.FormatPercent, wantOK: true},
		{name: "whole percentage input", raw: "25", target: domain.FormatPercent, wantValue: 0.25, wantFormat: domain.FormatPercent, wantOK: true},
		{name: "integer target rounds only whole values", raw: "12,5", target: domain.FormatInteger, wantValue: 12.5, wantFormat: domain.FormatInteger, wantOK: true},
		{name: "integer target typed value", raw: "166", target: domain.FormatInteger, wantValue: int64(166), wantFormat: domain.FormatInteger, wantOK: true},
		{name: "ratio target", raw: "12,5", target: domain.FormatRatio, wantValue: 12.5, wantFormat: domain.FormatRatio, wantOK: true},
		{name: "currency target", raw: "12", target: domain.FormatCurrency, wantValue: float64(12), wantFormat: domain.FormatCurrency, wantOK: true},
		{name: "text stays text", raw: "12,50", target: domain.FormatText, wantValue: "12,50", wantFormat: domain.FormatText, wantOK: false},
		{name: "numeric fallback", numeric: &numeric, target: domain.FormatRatio, wantValue: numeric, wantFormat: domain.FormatRatio, wantOK: true},
		{name: "numeric fallback default format", numeric: &numeric, wantValue: numeric, wantFormat: domain.FormatCurrency, wantOK: true},
		{name: "bad raw does not use numeric fallback", raw: "N/A", numeric: &numeric, target: domain.FormatRatio, wantOK: false},
		{name: "invalid number", raw: "CCC", wantOK: false},
		{name: "nan numeric fallback", numeric: &nan, target: domain.FormatCurrency, wantOK: false},
		{name: "infinite raw is invalid", raw: "1e9999", numeric: &infinity, target: domain.FormatCurrency, wantOK: false},
		{name: "unknown format", raw: "3", target: domain.ValueFormat("unknown"), wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, format, ok := ExcelCellValue(tt.raw, tt.numeric, tt.target)
			if ok != tt.wantOK || format != tt.wantFormat {
				t.Fatalf("ExcelCellValue() = (%v, %q, %v), want format %q and ok %v",
					value, format, ok, tt.wantFormat, tt.wantOK)
			}
			if tt.wantOK || tt.target == domain.FormatText {
				if !sameExcelValue(value, tt.wantValue) {
					t.Errorf("value = %#v, want %#v", value, tt.wantValue)
				}
			}
		})
	}
}

func sameExcelValue(got, want any) bool {
	gotFloat, gotIsFloat := got.(float64)
	wantFloat, wantIsFloat := want.(float64)
	if gotIsFloat && wantIsFloat {
		return math.Abs(gotFloat-wantFloat) < 1e-12
	}
	return got == want
}
