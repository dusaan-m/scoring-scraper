package domain

import "testing"

func TestFormatIssueReason(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "empty",
			raw:  "   ",
			want: "",
		},
		{
			name: "kompletni2021 500",
			raw:  "fetch kompletni2021: fetch financial data: unexpected HTTP status 500",
			want: "scoring.rs returned server error (HTTP 500) for complete financial statements (2021+) — company may be missing full financial filings",
		},
		{
			name: "skraceni 500",
			raw:  "fetch skraceni: fetch financial data: unexpected HTTP status 500",
			want: "scoring.rs returned server error (HTTP 500) while fetching short-form financial statements",
		},
		{
			name: "company not found",
			raw:  "company not found",
			want: "Company not found on scoring.rs (no matching registration number or name)",
		},
		{
			name: "no financial data warnings",
			raw:  "skraceni: no financial data",
			want: "No short-form financial records available on scoring.rs",
		},
		{
			name: "kompletni no financial data",
			raw:  "kompletni2021: no financial data",
			want: "No complete financial records (2021+) available on scoring.rs",
		},
		{
			name: "timeout",
			raw:  "fetch skraceni: Get \"http://example.com\": context deadline exceeded",
			want: "Request to scoring.rs timed out",
		},
		{
			name: "custom pass-through",
			raw:  "lookup failed",
			want: "lookup failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatIssueReason(tc.raw); got != tc.want {
				t.Errorf("FormatIssueReason(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestFormatItemIssuesDeduplicates(t *testing.T) {
	got := FormatItemIssues(
		"company not found",
		[]string{"company not found", "skraceni: no financial data", "kompletni2021: no financial data"},
	)
	want := "Company not found on scoring.rs (no matching registration number or name); No short-form financial records available on scoring.rs; No complete financial records (2021+) available on scoring.rs"
	if got != want {
		t.Errorf("FormatItemIssues() = %q, want %q", got, want)
	}
}
