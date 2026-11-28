package scraper

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// SearchResult contains the company identity and basic registration details
// returned by the scoring.rs company search.
type SearchResult struct {
	CompanyURL   string
	Slug         string
	InternalID   string
	ResolvedName string
	FullName     string
	MB           string
	PIB          string
}

// ExtractInternalID extracts the numeric identifier at the end of a company slug.
func ExtractInternalID(link string) string {
	slug := lastPathSegment(link)
	separator := strings.LastIndexByte(slug, '_')
	if separator < 0 || separator == len(slug)-1 {
		return ""
	}
	candidate := slug[separator+1:]
	if !isASCIIDigits(candidate) {
		return ""
	}
	return candidate
}

// ExtractSlug extracts a company slug from a scoring.rs company URL.
func ExtractSlug(link string) string {
	parsed, err := url.Parse(link)
	if err != nil {
		return ""
	}
	segments := strings.Split(strings.Trim(parsed.EscapedPath(), "/"), "/")
	if len(segments) < 2 || !strings.EqualFold(segments[0], "Firma") {
		return ""
	}
	switch strings.ToLower(segments[1]) {
	case "finansijskipodaci":
		if len(segments) > 3 && strings.EqualFold(segments[2], "skraceni") {
			return segments[3]
		}
	case "finansijskipodacikompletni2021":
		if len(segments) > 2 {
			return segments[2]
		}
	default:
		return segments[1]
	}
	return ""
}

// ParseSearchResults parses company result rows from the search response.
func ParseSearchResults(baseURL string, htmlBytes []byte) ([]SearchResult, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse scoring base URL: %w", err)
	}
	if base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("parse scoring base URL: absolute URL required")
	}

	html := string(htmlBytes)
	if !strings.Contains(strings.ToLower(html), "<table") {
		html = "<table><tbody>" + html + "</tbody></table>"
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		return nil, fmt.Errorf("parse company search response: %w", err)
	}

	results := make([]SearchResult, 0)
	seen := make(map[string]struct{})
	doc.Find("a[href]").Each(func(_ int, anchor *goquery.Selection) {
		href, exists := anchor.Attr("href")
		if !exists {
			return
		}
		link, err := url.Parse(strings.TrimSpace(href))
		if err != nil || !isCompanyLink(link) {
			return
		}
		companyURL := base.ResolveReference(link).String()
		if _, exists := seen[companyURL]; exists {
			return
		}
		slug := ExtractSlug(href)
		internalID := ExtractInternalID(slug)
		if slug == "" || internalID == "" {
			return
		}

		fullName, _ := anchor.Attr("title")
		fullName = strings.TrimSpace(fullName)
		resolvedName := strings.TrimSpace(anchor.Text())
		if resolvedName == "" {
			resolvedName = fullName
		}

		result := SearchResult{
			CompanyURL:   companyURL,
			Slug:         slug,
			InternalID:   internalID,
			ResolvedName: resolvedName,
			FullName:     fullName,
		}
		if row := anchor.Closest("tr"); row.Length() > 0 {
			dataRow := row.Next()
			if dataRow.Is("tr.data-row") {
				result.MB = strings.TrimSpace(dataRow.Find("td").Eq(0).Text())
				result.PIB = strings.TrimSpace(dataRow.Find("td").Eq(1).Text())
			}
		}
		seen[companyURL] = struct{}{}
		results = append(results, result)
	})
	return results, nil
}

// SelectBestMatch selects the closest result to a company name or MB query.
func SelectBestMatch(results []SearchResult, query string) (SearchResult, bool) {
	if len(results) == 0 {
		return SearchResult{}, false
	}
	query = strings.TrimSpace(query)
	if isASCIIDigits(query) && len(query) >= 6 {
		normalizedQuery := normalizeDigits(query)
		for _, result := range results {
			mb := strings.TrimSpace(result.MB)
			if isASCIIDigits(mb) && normalizeDigits(mb) == normalizedQuery {
				return result, true
			}
		}
	} else {
		for _, result := range results {
			if strings.EqualFold(strings.TrimSpace(result.ResolvedName), query) ||
				strings.EqualFold(strings.TrimSpace(result.FullName), query) {
				return result, true
			}
		}
		lowerQuery := strings.ToLower(query)
		for _, result := range results {
			resolved := strings.ToLower(strings.TrimSpace(result.ResolvedName))
			full := strings.ToLower(strings.TrimSpace(result.FullName))
			if strings.HasPrefix(resolved, lowerQuery) || strings.HasPrefix(full, lowerQuery) {
				return result, true
			}
		}
		for _, result := range results {
			resolved := strings.ToLower(strings.TrimSpace(result.ResolvedName))
			full := strings.ToLower(strings.TrimSpace(result.FullName))
			if strings.Contains(resolved, lowerQuery) || strings.Contains(full, lowerQuery) {
				return result, true
			}
		}
	}
	return results[0], true
}

// SearchCompany searches scoring.rs for a company matching query.
func (c *ScoringClient) SearchCompany(ctx context.Context, query string) (SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchResult{}, ErrCompanyNotFound
	}
	searchURL := c.cfg.BaseURL + "/Korisnik/PretragaAjax"
	form := url.Values{
		"query": {query},
		"page":  {"1"},
		"sort":  {"0"},
		"modal": {"false"},
	}
	resp, body, err := c.doAuthenticatedRequest(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, searchURL, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	if err != nil {
		return SearchResult{}, fmt.Errorf("search company: %w", err)
	}
	defer closeResponse(resp)
	if resp.StatusCode != http.StatusOK {
		return SearchResult{}, fmt.Errorf("search company: unexpected HTTP status %d", resp.StatusCode)
	}
	results, err := ParseSearchResults(c.cfg.BaseURL, body)
	if err != nil {
		return SearchResult{}, err
	}
	result, ok := SelectBestMatch(results, query)
	if !ok {
		return SearchResult{}, ErrCompanyNotFound
	}
	return result, nil
}

func isCompanyLink(link *url.URL) bool {
	if link == nil || link.Scheme == "javascript" || link.Fragment != "" {
		return false
	}
	segments := strings.Split(strings.Trim(link.EscapedPath(), "/"), "/")
	return len(segments) == 2 &&
		strings.EqualFold(segments[0], "Firma") &&
		ExtractInternalID(segments[1]) != ""
}

func lastPathSegment(link string) string {
	parsed, err := url.Parse(link)
	if err != nil {
		return ""
	}
	path := strings.TrimRight(parsed.EscapedPath(), "/")
	if path == "" {
		return ""
	}
	segments := strings.Split(path, "/")
	return segments[len(segments)-1]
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

func normalizeDigits(value string) string {
	normalized := strings.TrimLeft(value, "0")
	if normalized == "" {
		return "0"
	}
	return normalized
}
