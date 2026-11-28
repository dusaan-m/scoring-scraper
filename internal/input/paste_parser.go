package input

import (
	"fmt"
	"strings"
)

// ParsePaste parses pasted identifiers, names, or a tabular selection.
func ParsePaste(raw string) (*TabularData, error) {
	raw = strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if raw == "" {
		return nil, fmt.Errorf("pasted input is empty")
	}

	delimiter := detectDelimiter(raw, true)
	records, err := readDelimited(raw, delimiter)
	if err != nil {
		return nil, fmt.Errorf("parse pasted input: %w", err)
	}
	filtered := records[:0]
	for _, record := range records {
		if !isEmptyRecord(record) {
			for i := range record {
				record[i] = strings.TrimSpace(record[i])
			}
			filtered = append(filtered, record)
		}
	}
	records = filtered
	if len(records) == 0 {
		return nil, fmt.Errorf("pasted input contains no values")
	}

	if len(records) == 1 && len(records[0]) > 1 && !hasRecognizedPasteHeader(records[0]) {
		mbCount := 0
		for _, value := range records[0] {
			if looksLikeMB(value) {
				mbCount++
			}
		}
		if mbCount == 0 || mbCount == len(records[0]) ||
			(mbCount > 1 && mbCount*2 >= len(records[0])) {
			records = splitRecordIntoList(records[0])
		}
	}

	width := 0
	for _, record := range records {
		if len(record) > width {
			width = len(record)
		}
	}
	if width == 1 {
		values := make([]string, 0, len(records))
		for _, record := range records {
			values = append(values, record[0])
		}
		header := "Naziv"
		if mostlyMBValues(values) {
			header = "MB"
		}
		headers := []string{header}
		return &TabularData{
			Headers:    headers,
			Rows:       mapRecords(headers, records),
			Encoding:   "UTF-8",
			Separator:  string(delimiter),
			SourceType: "paste",
		}, nil
	}

	headers := make([]string, width)
	dataRecords := records
	if hasRecognizedPasteHeader(records[0]) {
		for i := range headers {
			if i < len(records[0]) {
				headers[i] = records[0][i]
			}
		}
		headers = uniqueHeaders(headers)
		dataRecords = records[1:]
	} else {
		allValues := make([]string, 0)
		for _, record := range records {
			allValues = append(allValues, record...)
		}
		if allValuesAreMBs(allValues) {
			headers = []string{"MB"}
			dataRecords = splitRecordIntoList(allValues)
			return &TabularData{
				Headers:    headers,
				Rows:       mapRecords(headers, dataRecords),
				Encoding:   "UTF-8",
				Separator:  string(delimiter),
				SourceType: "paste",
			}, nil
		}
		mbColumn := findMBColumn(records, width)
		if mbColumn < 0 {
			header := "Naziv"
			if mostlyMBValues(allValues) {
				header = "MB"
			}
			headers = []string{header}
			dataRecords = splitRecordIntoList(allValues)
			return &TabularData{
				Headers:    headers,
				Rows:       mapRecords(headers, dataRecords),
				Encoding:   "UTF-8",
				Separator:  string(delimiter),
				SourceType: "paste",
			}, nil
		}
		for i := range headers {
			switch {
			case i == mbColumn:
				headers[i] = "MB"
			case width == 2 && mbColumn >= 0:
				headers[i] = "Naziv"
			case i == 0:
				headers[i] = "Naziv"
			default:
				headers[i] = fmt.Sprintf("Column%d", i+1)
			}
		}
		headers = uniqueHeaders(headers)
	}

	return &TabularData{
		Headers:    headers,
		Rows:       mapRecords(headers, dataRecords),
		Encoding:   "UTF-8",
		Separator:  string(delimiter),
		SourceType: "paste",
	}, nil
}

func splitRecordIntoList(record []string) [][]string {
	records := make([][]string, len(record))
	for i, value := range record {
		records[i] = []string{value}
	}
	return records
}

func hasRecognizedPasteHeader(record []string) bool {
	for _, value := range record {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "mb", "matični broj", "maticni broj", "matični broj subjekta",
			"naziv", "ime", "name", "company", "company name", "poslovno ime":
			return true
		}
	}
	return false
}

func mostlyMBValues(values []string) bool {
	if len(values) == 0 {
		return false
	}
	count := 0
	for _, value := range values {
		if looksLikeMB(value) {
			count++
		}
	}
	return count*2 > len(values)
}

func allValuesAreMBs(values []string) bool {
	if len(values) == 0 {
		return false
	}
	for _, value := range values {
		if !looksLikeMB(value) {
			return false
		}
	}
	return true
}

func looksLikeMB(value string) bool {
	value = strings.TrimSpace(NormalizeMB(value))
	if len(value) < 6 || len(value) > 8 {
		return false
	}
	return isASCIIDigits(value)
}

func findMBColumn(records [][]string, width int) int {
	bestColumn, bestCount := -1, 0
	for column := 0; column < width; column++ {
		count, present := 0, 0
		for _, record := range records {
			if column < len(record) && strings.TrimSpace(record[column]) != "" {
				present++
				if looksLikeMB(record[column]) {
					count++
				}
			}
		}
		if present > 0 && count*2 > present && count > bestCount {
			bestColumn, bestCount = column, count
		}
	}
	return bestColumn
}
