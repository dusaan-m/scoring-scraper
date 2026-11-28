package export

import (
	"math"
	"strings"
	"unicode"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
)

type ParsedNumber struct {
	Value      float64
	ExcelValue float64
	IsPercent  bool
	IsInteger  bool
	FormatHint domain.ValueFormat
	Valid      bool
}

// ParseNumber parses a number using the same Serbian separators as financial data.
func ParseNumber(raw string) ParsedNumber {
	parsed := ParsedNumber{}
	number, ok := scraper.ParseSerbianNumber(raw)
	if !ok || math.IsNaN(*number) || math.IsInf(*number, 0) {
		return parsed
	}

	normalized := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	parsed.IsPercent = strings.HasSuffix(normalized, "%")
	if parsed.IsPercent {
		normalized = strings.TrimSuffix(normalized, "%")
	}
	rawIntegerPart := strings.TrimSuffix(strings.TrimSpace(raw), "%")
	if strings.HasPrefix(rawIntegerPart, "+") || strings.HasPrefix(rawIntegerPart, "-") {
		rawIntegerPart = rawIntegerPart[1:]
	}
	if comma := strings.IndexByte(rawIntegerPart, ','); comma >= 0 {
		rawIntegerPart = rawIntegerPart[:comma]
	}
	hasSpaceThousands := strings.ContainsFunc(rawIntegerPart, unicode.IsSpace)
	if strings.HasPrefix(normalized, "+") || strings.HasPrefix(normalized, "-") {
		normalized = normalized[1:]
	}

	decimalPlaces := 0
	hasDecimal := false
	hasThousands := false
	if comma := strings.IndexByte(normalized, ','); comma >= 0 {
		hasDecimal = true
		decimalPlaces = len(normalized) - comma - 1
		hasThousands = strings.Contains(normalized[:comma], ".") || hasSpaceThousands
	} else if dot := strings.IndexByte(normalized, '.'); dot >= 0 {
		parts := strings.Split(normalized, ".")
		if len(parts) == 2 && len(parts[1]) != 3 {
			hasDecimal = true
			decimalPlaces = len(parts[1])
		} else {
			hasThousands = true
		}
	}

	parsed.Value = *number
	parsed.ExcelValue = parsed.Value
	parsed.IsInteger = !parsed.IsPercent && math.Mod(parsed.Value, 1) == 0
	switch {
	case parsed.IsPercent:
		parsed.FormatHint = domain.FormatPercent
		parsed.ExcelValue /= 100
	case hasDecimal && (hasThousands || decimalPlaces == 2):
		parsed.FormatHint = domain.FormatCurrency
	case parsed.IsInteger:
		parsed.FormatHint = domain.FormatInteger
	default:
		parsed.FormatHint = domain.FormatRatio
	}
	parsed.Valid = true
	return parsed
}

// ExcelNumberFormat returns the Excel display format for a domain value format.
func ExcelNumberFormat(format domain.ValueFormat) string {
	switch format {
	case domain.FormatCurrency:
		return "#,##0.00"
	case domain.FormatPercent:
		return "0.0%"
	case domain.FormatRatio:
		return "0.00"
	case domain.FormatInteger:
		return "#,##0"
	case domain.FormatText:
		return "@"
	default:
		return "#,##0.00"
	}
}

// ExcelCellValue resolves the numeric Go value and display format for an Excel cell.
func ExcelCellValue(raw string, numeric *float64, target domain.ValueFormat) (any, domain.ValueFormat, bool) {
	if target == domain.FormatText {
		return raw, domain.FormatText, false
	}

	parsed := ParseNumber(raw)
	if !parsed.Valid && strings.TrimSpace(raw) == "" && numeric != nil {
		if math.IsNaN(*numeric) || math.IsInf(*numeric, 0) {
			return nil, "", false
		}
		parsed = ParsedNumber{
			Value:      *numeric,
			ExcelValue: *numeric,
			FormatHint: domain.FormatCurrency,
			Valid:      true,
		}
	}
	if !parsed.Valid {
		return nil, "", false
	}

	format := target
	if format == "" {
		format = parsed.FormatHint
	}
	value := parsed.Value
	switch format {
	case domain.FormatInteger:
		if math.Mod(value, 1) == 0 {
			return int64(math.Round(value)), domain.FormatInteger, true
		}
		return value, domain.FormatInteger, true
	case domain.FormatPercent:
		if parsed.IsPercent || math.Abs(value) > 1 {
			value /= 100
		}
		return value, domain.FormatPercent, true
	case domain.FormatCurrency, domain.FormatRatio:
		return value, format, true
	default:
		return nil, "", false
	}
}
