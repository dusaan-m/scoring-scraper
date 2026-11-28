package analytics

import (
	"math"
	"sort"
	"strings"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
)

var trackedYoYMetrics = []string{
	"Poslovni prihodi",
	"EBITDA",
	"Neto rezultat",
	"Broj zaposlenih",
}

type YoYMetric struct {
	FromYear   int
	ToYear     int
	GrowthRate float64
}

type DerivedMetrics struct {
	Years           []int
	YoY             map[string][]YoYMetric
	LatestYoY       map[string]*float64
	RevenueCAGR     *float64
	EBITDACAGR      *float64
	AvgRevenue      *float64
	AvgEBITDA       *float64
	AvgEBITDAMargin *float64
	AvgEmployees    *float64
	AnomalyFlags    []string
}

// Compute derives growth, averages, and anomaly flags for the selected years.
func Compute(table domain.FinancialTable, selectedYears []int) DerivedMetrics {
	years := append([]int(nil), selectedYears...)
	sort.Ints(years)
	years = deduplicateYears(years)

	result := DerivedMetrics{
		Years:     years,
		YoY:       make(map[string][]YoYMetric),
		LatestYoY: make(map[string]*float64),
	}
	values := make(map[string]map[int]float64)
	for metric, byYear := range table {
		selected := make(map[int]float64)
		for _, year := range years {
			if metricValue, exists := byYear[year]; exists {
				if value, ok := metricNumber(metricValue); ok {
					selected[year] = value
				}
			}
		}
		values[metric] = selected
	}

	for _, metric := range trackedYoYMetrics {
		byYear := values[metric]
		for i := 1; i < len(years); i++ {
			fromYear, toYear := years[i-1], years[i]
			prev, prevOK := byYear[fromYear]
			curr, currOK := byYear[toYear]
			if !prevOK || !currOK || prev == 0 {
				continue
			}
			growth := (curr - prev) / math.Abs(prev)
			result.YoY[metric] = append(result.YoY[metric], YoYMetric{
				FromYear: fromYear, ToYear: toYear, GrowthRate: growth,
			})
			latest := growth
			result.LatestYoY[metric] = &latest
		}
	}

	result.RevenueCAGR = cagr(values["Poslovni prihodi"], years)
	result.EBITDACAGR = cagr(values["EBITDA"], years)
	result.AvgRevenue = average(values["Poslovni prihodi"], years)
	result.AvgEBITDA = average(values["EBITDA"], years)
	result.AvgEmployees = average(values["Broj zaposlenih"], years)
	result.AvgEBITDAMargin = averageMargin(table, values, years)
	result.AnomalyFlags = anomalies(values, result.YoY, years)
	return result
}

func deduplicateYears(years []int) []int {
	if len(years) < 2 {
		return years
	}
	unique := years[:1]
	for _, year := range years[1:] {
		if year != unique[len(unique)-1] {
			unique = append(unique, year)
		}
	}
	return unique
}

func metricNumber(value domain.MetricValue) (float64, bool) {
	if value.Numeric != nil {
		if math.IsNaN(*value.Numeric) || math.IsInf(*value.Numeric, 0) {
			return 0, false
		}
		return *value.Numeric, true
	}
	parsed, ok := scraper.ParseSerbianNumber(value.Raw)
	if !ok || math.IsNaN(*parsed) || math.IsInf(*parsed, 0) {
		return 0, false
	}
	return *parsed, true
}

func cagr(values map[int]float64, years []int) *float64 {
	firstYear, first, firstOK := firstValue(values, years)
	lastYear, last, lastOK := lastValue(values, years)
	if !firstOK || !lastOK || lastYear <= firstYear || first <= 0 || last <= 0 {
		return nil
	}
	value := math.Pow(last/first, 1/float64(lastYear-firstYear)) - 1
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func average(values map[int]float64, years []int) *float64 {
	sum := 0.0
	count := 0
	for _, year := range years {
		if value, ok := values[year]; ok {
			sum += value
			count++
		}
	}
	if count == 0 {
		return nil
	}
	result := sum / float64(count)
	return &result
}

func averageMargin(table domain.FinancialTable, values map[string]map[int]float64, years []int) *float64 {
	marginValues := make(map[int]float64)
	for _, year := range years {
		if metric, exists := table["EBITDA margin"][year]; exists {
			if margin, ok := metricNumber(metric); ok {
				if strings.HasSuffix(strings.TrimSpace(metric.Raw), "%") || math.Abs(margin) > 1 {
					margin /= 100
				}
				marginValues[year] = margin
				continue
			}
		}
		ebitda, hasEBITDA := values["EBITDA"][year]
		revenue, hasRevenue := values["Poslovni prihodi"][year]
		if hasEBITDA && hasRevenue && revenue > 0 {
			marginValues[year] = ebitda / revenue
		}
	}
	return average(marginValues, years)
}

func anomalies(values map[string]map[int]float64, yoy map[string][]YoYMetric, years []int) []string {
	flags := make([]string, 0, 4)
	if value, ok := latestValue(values["Kapital"], years); ok && value < 0 {
		flags = append(flags, "Negative Equity")
	}
	if value, ok := latestValue(values["Neto rezultat"], years); ok && value < 0 {
		flags = append(flags, "Loss Making (Latest Year)")
	}
	if value, ok := latestValue(values["Broj zaposlenih"], years); ok && value == 0 {
		flags = append(flags, "Zero Employees")
	}
	for _, entry := range yoy["Poslovni prihodi"] {
		if entry.GrowthRate < -0.30 {
			flags = append(flags, "Revenue Drop >30% YoY")
			break
		}
	}
	return flags
}

func firstValue(values map[int]float64, years []int) (int, float64, bool) {
	for _, year := range years {
		if value, ok := values[year]; ok {
			return year, value, true
		}
	}
	return 0, 0, false
}

func lastValue(values map[int]float64, years []int) (int, float64, bool) {
	for i := len(years) - 1; i >= 0; i-- {
		if value, ok := values[years[i]]; ok {
			return years[i], value, true
		}
	}
	return 0, 0, false
}

func latestValue(values map[int]float64, years []int) (float64, bool) {
	_, value, ok := lastValue(values, years)
	return value, ok
}
