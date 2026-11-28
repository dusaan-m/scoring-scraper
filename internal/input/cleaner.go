package input

import (
	"strings"
	"unicode"
)

// CleanExcelValue removes surrounding whitespace and Excel formula quoting.
func CleanExcelValue(raw string) string {
	value := strings.TrimFunc(raw, unicode.IsSpace)
	for value != "" {
		if strings.HasPrefix(value, "=") {
			value = strings.TrimFunc(value[1:], unicode.IsSpace)
			continue
		}
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = strings.TrimFunc(value[1:len(value)-1], unicode.IsSpace)
			continue
		}
		break
	}
	return value
}

// NormalizeMB removes whitespace from an MB identifier without changing its digits.
func NormalizeMB(raw string) string {
	value := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, CleanExcelValue(raw))
	if isASCIIDigits(strings.TrimSuffix(value, ".0")) && strings.HasSuffix(value, ".0") {
		return strings.TrimSuffix(value, ".0")
	}
	return value
}

// NormalizeNaziv cleans a company name and collapses whitespace.
func NormalizeNaziv(raw string) string {
	return strings.Join(strings.Fields(CleanExcelValue(raw)), " ")
}

// CanonicalDedupKey prefers a normalized MB identifier over a company name.
func CanonicalDedupKey(mb, naziv string) (key string, idType string) {
	if normalizedMB := NormalizeMB(mb); normalizedMB != "" {
		return normalizedMB, "mb"
	}
	if normalizedNaziv := strings.ToLower(NormalizeNaziv(naziv)); normalizedNaziv != "" {
		return normalizedNaziv, "naziv"
	}
	return "", ""
}

func isASCIIDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
