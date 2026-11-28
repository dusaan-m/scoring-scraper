package analytics

import (
	"math"
	"reflect"
	"testing"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestComputeDerivedMetrics(t *testing.T) {
	table := domain.FinancialTable{
		"Poslovni prihodi": {
			2020: {Raw: "100"},
			2021: {Numeric: floatPointer(200)},
			2022: {Raw: "130"},
			2023: {Raw: "80"},
		},
		"EBITDA": {
			2020: {Raw: "10"},
			2021: {Raw: "20"},
			2022: {Raw: "30"},
			2023: {Raw: "40"},
		},
		"Neto rezultat": {
			2020: {Raw: "-100"},
			2021: {Raw: "-50"},
			2022: {Raw: "0"},
			2023: {Raw: "-10"},
		},
		"Broj zaposlenih": {
			2020: {Raw: "10"},
			2021: {Raw: "20"},
			2022: {Raw: "5"},
			2023: {Raw: "0"},
		},
		"Kapital": {
			2020: {Raw: "100"},
			2023: {Raw: "-1"},
		},
		"EBITDA margin": {
			2020: {Raw: "15%"},
			2022: {Numeric: floatPointer(20)},
		},
	}
	got := Compute(table, []int{2023, 2021, 2020, 2022, 2021})

	if !reflect.DeepEqual(got.Years, []int{2020, 2021, 2022, 2023}) {
		t.Fatalf("Years = %v", got.Years)
	}
	assertNear(t, *got.RevenueCAGR, math.Pow(0.8, 1.0/3)-1)
	assertNear(t, *got.EBITDACAGR, math.Pow(4, 1.0/3)-1)
	assertNear(t, *got.AvgRevenue, 127.5)
	assertNear(t, *got.AvgEBITDA, 25)
	assertNear(t, *got.AvgEmployees, 8.75)
	assertNear(t, *got.AvgEBITDAMargin, (0.15+0.1+0.2+0.5)/4)

	revenueYoY := got.YoY["Poslovni prihodi"]
	if len(revenueYoY) != 3 {
		t.Fatalf("revenue YoY entries = %v", revenueYoY)
	}
	if revenueYoY[0].FromYear != 2020 || revenueYoY[0].ToYear != 2021 {
		t.Errorf("first revenue pair = %+v", revenueYoY[0])
	}
	assertNear(t, revenueYoY[0].GrowthRate, 1)
	assertNear(t, *got.LatestYoY["Poslovni prihodi"], 80.0/130-1)
	if len(got.YoY["Neto rezultat"]) != 2 {
		t.Fatalf("net result YoY entries = %v", got.YoY["Neto rezultat"])
	}
	assertNear(t, got.YoY["Neto rezultat"][0].GrowthRate, 0.5)
	assertNear(t, got.YoY["Neto rezultat"][1].GrowthRate, 1)
	assertNear(t, *got.LatestYoY["Broj zaposlenih"], -1)

	wantFlags := []string{
		"Negative Equity",
		"Loss Making (Latest Year)",
		"Zero Employees",
		"Revenue Drop >30% YoY",
	}
	if !reflect.DeepEqual(got.AnomalyFlags, wantFlags) {
		t.Errorf("AnomalyFlags = %v, want %v", got.AnomalyFlags, wantFlags)
	}
}

func TestComputeMissingYearsAndInvalidValues(t *testing.T) {
	nan := math.NaN()
	infinity := math.Inf(1)
	table := domain.FinancialTable{
		"Poslovni prihodi": {
			2020: {Raw: "100"},
			2021: {Raw: "N/A"},
			2022: {Raw: "70"},
			2023: {Numeric: &nan, Raw: "999"},
			2024: {Numeric: &infinity},
			2025: {Raw: "50"},
		},
		"EBITDA": {
			2020: {Raw: "100"},
			2022: {Raw: "-10"},
			2025: {Raw: "20"},
		},
		"Broj zaposlenih": {
			2020: {Raw: "3"},
			2025: {Raw: "6"},
		},
	}
	got := Compute(table, []int{2025, 2024, 2023, 2022, 2021, 2020})

	if len(got.YoY["Poslovni prihodi"]) != 0 {
		t.Errorf("YoY bridged missing selected years: %v", got.YoY["Poslovni prihodi"])
	}
	if got.RevenueCAGR == nil {
		t.Fatal("expected CAGR across earliest and latest available values")
	}
	assertNear(t, *got.RevenueCAGR, math.Pow(0.5, 1.0/5)-1)
	assertNear(t, *got.AvgRevenue, (100+70+50)/3.0)
	assertNear(t, *got.AvgEBITDA, (100-10+20)/3.0)
	assertNear(t, *got.AvgEmployees, 4.5)
	assertNear(t, *got.AvgEBITDAMargin, (1-10.0/70+20.0/50)/3)
	if len(got.AnomalyFlags) != 0 {
		t.Errorf("unexpected anomaly flags: %v", got.AnomalyFlags)
	}
}

func TestComputeZeroBasesAndCAGRRequirements(t *testing.T) {
	table := domain.FinancialTable{
		"Poslovni prihodi": {
			2020: {Raw: "0"},
			2021: {Raw: "20"},
			2022: {Raw: "10"},
		},
		"EBITDA": {
			2020: {Raw: "-10"},
			2021: {Raw: "-5"},
			2022: {Raw: "10"},
		},
		"Neto rezultat": {
			2020: {Raw: "0"},
			2021: {Raw: "20"},
			2022: {Raw: "10"},
		},
	}
	got := Compute(table, []int{2020, 2021, 2022})

	if len(got.YoY["Poslovni prihodi"]) != 1 || got.YoY["Poslovni prihodi"][0].FromYear != 2021 {
		t.Errorf("revenue YoY with zero base = %v", got.YoY["Poslovni prihodi"])
	}
	if got.RevenueCAGR != nil {
		t.Errorf("RevenueCAGR = %v, want nil with a zero start", *got.RevenueCAGR)
	}
	if got.EBITDACAGR != nil {
		t.Errorf("EBITDACAGR = %v, want nil with a non-positive start", *got.EBITDACAGR)
	}
	if len(got.YoY["EBITDA"]) != 2 {
		t.Fatalf("EBITDA YoY entries = %v", got.YoY["EBITDA"])
	}
	assertNear(t, got.YoY["EBITDA"][0].GrowthRate, 0.5)
	assertNear(t, got.YoY["EBITDA"][1].GrowthRate, 3)
}

func TestComputeEmptyAndSingleYear(t *testing.T) {
	empty := Compute(nil, []int{2022, 2020, 2022})
	if !reflect.DeepEqual(empty.Years, []int{2020, 2022}) {
		t.Errorf("empty Years = %v", empty.Years)
	}
	if empty.AvgRevenue != nil || empty.AvgEBITDA != nil || empty.AvgEBITDAMargin != nil ||
		empty.AvgEmployees != nil || empty.RevenueCAGR != nil || empty.EBITDACAGR != nil {
		t.Errorf("empty table returned values: %+v", empty)
	}
	if len(empty.AnomalyFlags) != 0 {
		t.Errorf("empty anomaly flags = %v", empty.AnomalyFlags)
	}

	table := domain.FinancialTable{
		"Poslovni prihodi": {2022: {Raw: "100"}},
		"EBITDA":           {2022: {Raw: "20"}},
		"Broj zaposlenih":  {2022: {Raw: "5"}},
	}
	single := Compute(table, []int{2022, 2022})
	if !reflect.DeepEqual(single.Years, []int{2022}) {
		t.Fatalf("single-year Years = %v", single.Years)
	}
	if single.RevenueCAGR != nil || single.EBITDACAGR != nil {
		t.Errorf("single-year CAGR values = (%v, %v), want nil", single.RevenueCAGR, single.EBITDACAGR)
	}
	if len(single.YoY) != 0 || len(single.LatestYoY) != 0 {
		t.Errorf("single-year YoY = (%v, %v), want empty", single.YoY, single.LatestYoY)
	}
	assertNear(t, *single.AvgRevenue, 100)
	assertNear(t, *single.AvgEBITDA, 20)
	assertNear(t, *single.AvgEBITDAMargin, 0.2)
	assertNear(t, *single.AvgEmployees, 5)
}

func TestComputeAnomalyThreshold(t *testing.T) {
	table := domain.FinancialTable{
		"Poslovni prihodi": {
			2020: {Raw: "100"},
			2021: {Raw: "70"},
			2022: {Raw: "48"},
		},
	}
	got := Compute(table, []int{2020, 2021, 2022})
	if !reflect.DeepEqual(got.AnomalyFlags, []string{"Revenue Drop >30% YoY"}) {
		t.Errorf("AnomalyFlags = %v", got.AnomalyFlags)
	}
}

func floatPointer(value float64) *float64 {
	return &value
}

func assertNear(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-10 {
		t.Errorf("got %.12g, want %.12g", got, want)
	}
}
