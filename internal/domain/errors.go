package domain

import (
	"fmt"
	"regexp"
	"strings"
)

var httpStatusPattern = regexp.MustCompile(`unexpected HTTP status (\d{3})`)

// FormatIssueReason translates technical scraper error or warning strings into
// clear, user-facing explanations while leaving already-readable messages intact.
func FormatIssueReason(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)

	switch lower {
	case "skraceni: no financial data":
		return "No short-form financial records available on scoring.rs"
	case "kompletni2021: no financial data":
		return "No complete financial records (2021+) available on scoring.rs"
	case "network: no data":
		return "No ownership or directors data available on scoring.rs"
	}

	if strings.Contains(lower, "company not found") {
		return "Company not found on scoring.rs (no matching registration number or name)"
	}
	if strings.Contains(lower, "invalid credentials") {
		return "Invalid scoring.rs credentials"
	}
	if strings.Contains(lower, "session expired") {
		return "scoring.rs session expired and automatic re-login failed"
	}
	if strings.Contains(lower, "rate limited") {
		return "Rate limited by scoring.rs (HTTP 429) — too many requests"
	}

	if match := httpStatusPattern.FindStringSubmatch(trimmed); len(match) == 2 {
		return formatHTTPStatusReason(match[1], lower)
	}

	if strings.Contains(lower, "context deadline exceeded") ||
		strings.Contains(lower, "i/o timeout") ||
		strings.Contains(lower, "client.timeout") {
		return "Request to scoring.rs timed out"
	}
	if strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "unexpected eof") {
		return "Network connection to scoring.rs failed"
	}

	return trimmed
}

func formatHTTPStatusReason(code, lower string) string {
	source := detectErrorSource(lower)
	switch code {
	case "500":
		if strings.Contains(lower, "kompletni2021") {
			return "scoring.rs returned server error (HTTP 500) for complete financial statements (2021+) — company may be missing full financial filings"
		}
		return fmt.Sprintf("scoring.rs returned server error (HTTP 500) while fetching %s", source)
	case "404":
		return fmt.Sprintf("Record not found on scoring.rs (HTTP 404) while fetching %s", source)
	case "403":
		return fmt.Sprintf("Access denied by scoring.rs (HTTP 403) while fetching %s", source)
	case "502", "503", "504":
		return fmt.Sprintf("scoring.rs is temporarily unavailable (HTTP %s) while fetching %s", code, source)
	default:
		return fmt.Sprintf("scoring.rs returned HTTP %s while fetching %s", code, source)
	}
}

func detectErrorSource(lower string) string {
	switch {
	case strings.Contains(lower, "kompletni2021"):
		return "complete financial statements (2021+)"
	case strings.Contains(lower, "skraceni"):
		return "short-form financial statements"
	case strings.Contains(lower, "network"):
		return "ownership & directors data"
	case strings.Contains(lower, "search"):
		return "company search"
	default:
		return "financial data"
	}
}

// FormatItemIssues combines an item's error message and warnings into a single
// deduplicated, human-readable string.
func FormatItemIssues(errorMessage string, warnings []string) string {
	parts := make([]string, 0, 1+len(warnings))
	seen := make(map[string]struct{}, 1+len(warnings))
	appendUnique := func(raw string) {
		formatted := FormatIssueReason(raw)
		if formatted == "" {
			return
		}
		if _, exists := seen[formatted]; exists {
			return
		}
		seen[formatted] = struct{}{}
		parts = append(parts, formatted)
	}

	appendUnique(errorMessage)
	for _, warning := range warnings {
		appendUnique(warning)
	}
	return strings.Join(parts, "; ")
}
