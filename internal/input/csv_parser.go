package input

import (
	"encoding/csv"
	"fmt"
	"io"
	"strings"
)

// ParseCSV decodes and parses delimited text into rows keyed by unique headers.
func ParseCSV(data []byte) (*TabularData, error) {
	text, encodingName, err := DecodeText(data)
	if err != nil {
		return nil, fmt.Errorf("decode CSV text: %w", err)
	}

	separator := rune(',')
	lines := strings.Split(text, "\n")
	hintLine := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		candidate := strings.TrimLeft(line, " ")
		if len(candidate) >= len("sep=") && strings.EqualFold(candidate[:len("sep=")], "sep=") {
			hint := strings.Trim(candidate[len("sep="):], " ")
			if len([]rune(hint)) != 1 {
				return nil, fmt.Errorf("invalid CSV separator hint %q", candidate)
			}
			separator = []rune(hint)[0]
			if separator != ',' && separator != ';' && separator != '\t' {
				return nil, fmt.Errorf("unsupported CSV separator %q", hint)
			}
			hintLine = i
		} else {
			break
		}
		break
	}
	if hintLine >= 0 {
		lines = append(lines[:hintLine], lines[hintLine+1:]...)
		text = strings.Join(lines, "\n")
	} else {
		separator = detectDelimiter(text, false)
	}

	records, err := readDelimited(text, separator)
	if err != nil {
		return nil, fmt.Errorf("parse CSV: %w", err)
	}
	for len(records) > 0 && isEmptyRecord(records[0]) {
		records = records[1:]
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("CSV contains no header row")
	}

	maxColumns := len(records[0])
	for _, record := range records[1:] {
		if len(record) > maxColumns {
			maxColumns = len(record)
		}
	}
	rawHeaders := append([]string(nil), records[0]...)
	for len(rawHeaders) < maxColumns {
		rawHeaders = append(rawHeaders, "")
	}
	headers := uniqueHeaders(rawHeaders)

	return &TabularData{
		Headers:    headers,
		Rows:       mapRecords(headers, records[1:]),
		Encoding:   encodingName,
		Separator:  string(separator),
		SourceType: "csv",
	}, nil
}

func readDelimited(text string, delimiter rune) ([][]string, error) {
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	var records [][]string
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func detectDelimiter(text string, allowSingleRecord bool) rune {
	delimiters := []rune{',', ';', '\t'}
	best := rune(',')
	bestScore := 0
	for _, delimiter := range delimiters {
		records, err := readDelimited(text, delimiter)
		if err != nil {
			continue
		}
		widths := make(map[int]int)
		nonEmptyRecords := 0
		for _, record := range records {
			if isEmptyRecord(record) {
				continue
			}
			nonEmptyRecords++
			if len(record) > 1 {
				widths[len(record)]++
			}
		}
		modeWidth, modeCount := 0, 0
		for width, count := range widths {
			if count > modeCount || (count == modeCount && width > modeWidth) {
				modeWidth, modeCount = width, count
			}
		}
		if modeCount < 2 && !(allowSingleRecord && nonEmptyRecords == 1 && modeCount == 1) {
			continue
		}
		score := modeCount*100 + modeWidth
		if modeCount == nonEmptyRecords {
			score += 20
		}
		if score > bestScore {
			best, bestScore = delimiter, score
		}
	}
	return best
}
