package domain

import "testing"

func TestCatalogHasUniquePopulatedMetrics(t *testing.T) {
	metrics := AllMetrics()
	seen := make(map[string]bool, len(metrics))
	for _, metric := range metrics {
		if metric.Key == "" || metric.EnglishName == "" || metric.Tooltip == "" ||
			metric.Group == "" || metric.Source == "" || metric.ValueFormat == "" {
			t.Errorf("metric has an empty field: %+v", metric)
		}
		if seen[metric.Key] {
			t.Errorf("duplicate metric key %q", metric.Key)
		}
		seen[metric.Key] = true
	}
	if len(metrics) != 77 {
		t.Errorf("AllMetrics() returned %d metrics, want 77", len(metrics))
	}
}

func TestCatalogContainsAllSpecifiedMetrics(t *testing.T) {
	skraceni := []string{
		"Scoring", "Kreditni limit", "Opsti racio likvidnosti (Acid test)", "Rigorozni racio likvidnosti",
		"Koeficijent zaduzenosti", "Koeficijent finansijske stabilnosti", "Stopa prinosa na ukupna poslovna sredstva",
		"Stopa prinosa na sopstvena poslovna sredstva", "Prosecan broj dana naplate potrazivanja",
		"Prosecan broj dana trajanja jednog obrta zaliha", "Prihodi po zaposlenom", "Neto rezultat po zaposlenom",
		"Kapital po zaposlenom", "Aktiva po zaposlenom", "EBITDA margin",
		"Stalna imovina", "Nematerijalna ulaganja", "Nekretnine, postrojenja, oprema i bioloska sredstva",
		"Obrtna imovina", "Zalihe", "Potrazivanja", "Gotovinski ekvivalenti i gotovina", "Ukupna aktiva",
		"Kapital", "Osnovni kapital", "Nerasporedjeni dobitak", "Gubitak", "Dugorocna rezervisanja", "Obaveze",
		"Dugorocne obaveze", "Kratkorocne obaveze", "Ukupna pasiva",
		"Ukupni prihodi", "Poslovni prihodi", "Prihodi od prodaje", "Finansijski prihodi", "Ostali prihodi",
		"Ukupni rashodi", "Poslovni rashodi", "Nabavna vrednost prodate robe", "Troskovi materijala",
		"Troskovi zarada, naknada i ostali licni rashodi", "Troskovi amortizacije i rezervisanja",
		"Finansijski rashodi", "Ostali rashodi", "EBIT", "EBITDA", "Neto rezultat", "Broj zaposlenih",
		"Svega prilivi gotovine", "Neto priliv gotovine iz poslovnih aktivnosti",
		"Neto priliv gotovine iz aktivnosti investiranja", "Neto priliv gotovine iz aktivnosti finansiranja",
		"Svega odlivi gotovine", "Neto odlivi gotovine iz poslovnih aktivnosti",
		"Neto odliv gotovine iz aktivnosti investiranja", "Neto odliv iz aktivnosti finansiranja",
		"Gotovina na pocetku obracunskog perioda", "Gotovina na kraju obracunskog perioda",
	}
	if len(skraceni) != 59 {
		t.Fatalf("test fixture contains %d skraceni keys, want 59 specified keys", len(skraceni))
	}
	for _, key := range skraceni {
		metric, ok := LookupMetric(key)
		if !ok {
			t.Errorf("missing skraceni metric %q", key)
			continue
		}
		if metric.Source != SourceSkraceni {
			t.Errorf("%q source = %q, want %q", key, metric.Source, SourceSkraceni)
		}
	}

	kompletni := []string{
		"Neto dug / EBITDA", "Velicina", "Apsolutni racio likvidnosti", "Odnos obaveza i kapitala",
		"Neto obrtna sredstva", "Koeficijent dugorocne zaduzenosti", "Koeficijent pokrica rashoda na ime kamate",
		"Period naplate potrazivanja", "Period prodaje zaliha", "Period konverzacije zaliha u gotovinu",
		"Prosecno vreme placanja obaveza prema dobavljacima", "Koeficijent obrta prosecnih obrtnih sredstava",
		"Stopa dobitka na prosecna obrtna sredstva", "Z Test", "Objasnjenje",
	}
	for _, key := range kompletni {
		metric, ok := LookupMetric(key)
		if !ok {
			t.Errorf("missing kompletni2021 metric %q", key)
			continue
		}
		if metric.Source != SourceKompletni2021 {
			t.Errorf("%q source = %q, want %q", key, metric.Source, SourceKompletni2021)
		}
	}

	for _, key := range []string{"Ownership", "Directors", "Related Entities"} {
		metric, ok := LookupMetric(key)
		if !ok {
			t.Errorf("missing network metric %q", key)
			continue
		}
		if metric.Source != SourceNetwork || metric.Group != GroupOwnershipGovernance || metric.ValueFormat != FormatText {
			t.Errorf("%q has unexpected definition: %+v", key, metric)
		}
	}

	if metric, _ := LookupMetric("Neto dug / EBITDA"); metric.Group != GroupRatiosCredit || metric.ValueFormat != FormatRatio {
		t.Errorf("Neto dug / EBITDA has unexpected definition: %+v", metric)
	}
	if metric, _ := LookupMetric("Velicina"); metric.Group != GroupKompletni2021 || metric.ValueFormat != FormatText {
		t.Errorf("Velicina has unexpected definition: %+v", metric)
	}
}

func TestCatalogHelpers(t *testing.T) {
	if !RequiresSkraceni([]string{"Ownership", "EBITDA"}) {
		t.Error("RequiresSkraceni should be true for a skraceni metric")
	}
	if RequiresSkraceni([]string{"Ownership", "unknown"}) {
		t.Error("RequiresSkraceni should be false without a skraceni metric")
	}
	if !RequiresKompletni([]string{"Neto dug / EBITDA"}) || !RequiresKompletni([]string{"Velicina"}) {
		t.Error("RequiresKompletni should be true for either kompletni2021 metric")
	}
	if RequiresKompletni([]string{"EBITDA", "unknown"}) {
		t.Error("RequiresKompletni should be false without a kompletni2021 metric")
	}
	if !RequiresNetwork([]string{"Directors"}) {
		t.Error("RequiresNetwork should be true for a network metric")
	}
	if RequiresNetwork([]string{"Scoring", "unknown"}) {
		t.Error("RequiresNetwork should be false without a network metric")
	}

	order := GroupOrder()
	wantOrder := []MetricGroup{
		GroupBalanceSheet, GroupIncomeStatement, GroupCashFlow,
		GroupRatiosCredit, GroupOwnershipGovernance, GroupKompletni2021,
	}
	if len(order) != len(wantOrder) {
		t.Fatalf("GroupOrder() returned %v, want %v", order, wantOrder)
	}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Errorf("GroupOrder()[%d] = %q, want %q", i, order[i], wantOrder[i])
		}
	}
	grouped := MetricsByGroup()
	for _, group := range wantOrder {
		if len(grouped[group]) == 0 {
			t.Errorf("MetricsByGroup() has no metrics for %q", group)
		}
		for _, metric := range grouped[group] {
			if metric.Group != group {
				t.Errorf("metric %q stored under wrong group %q", metric.Key, group)
			}
		}
	}

	all := AllMetrics()
	all[0].Key = "mutated"
	if _, ok := LookupMetric("mutated"); ok {
		t.Error("mutating AllMetrics() changed the catalog")
	}
	if _, ok := LookupMetric("Stalna imovina"); !ok {
		t.Error("AllMetrics() did not return a defensive copy")
	}
	if _, ok := LookupMetric("not a metric"); ok {
		t.Error("LookupMetric found an unknown key")
	}
}

func TestBuiltInPresetsReferToCatalogMetrics(t *testing.T) {
	wantNames := []string{"Key Metrics", "M&A Screening", "Basic", "Financial Statements", "Performance Ratios", "All"}
	presets := BuiltInPresets()
	if len(presets) != len(wantNames) {
		t.Fatalf("BuiltInPresets() returned %d presets, want %d", len(presets), len(wantNames))
	}
	for i, preset := range presets {
		if preset.Name != wantNames[i] {
			t.Errorf("preset[%d].Name = %q, want %q", i, preset.Name, wantNames[i])
		}
		if !preset.BuiltIn {
			t.Errorf("preset %q is not marked built-in", preset.Name)
		}
		if preset.Currency != CurrencyEUR {
			t.Errorf("preset %q currency = %q, want %q", preset.Name, preset.Currency, CurrencyEUR)
		}
		if len(preset.Categories) == 0 {
			t.Errorf("preset %q has no categories", preset.Name)
		}
		for _, key := range preset.Categories {
			if _, ok := LookupMetric(key); !ok {
				t.Errorf("preset %q contains unknown category %q", preset.Name, key)
			}
		}
	}

	presets[0].Categories[0] = "mutated"
	if _, ok := LookupMetric(BuiltInPresets()[0].Categories[0]); !ok {
		t.Error("mutating a preset changed a future BuiltInPresets() result")
	}
}
