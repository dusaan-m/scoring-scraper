package domain

type MetricSource string

const (
	SourceSkraceni      MetricSource = "skraceni"
	SourceKompletni2021 MetricSource = "kompletni2021"
	SourceNetwork       MetricSource = "network"
)

type MetricGroup string

const (
	GroupBalanceSheet        MetricGroup = "Balance Sheet"
	GroupIncomeStatement     MetricGroup = "Income Statement"
	GroupCashFlow            MetricGroup = "Cash Flow"
	GroupRatiosCredit        MetricGroup = "Ratios & Credit"
	GroupOwnershipGovernance MetricGroup = "Ownership & Governance"
	GroupKompletni2021       MetricGroup = "Kompletni 2021"
)

type ValueFormat string

const (
	FormatCurrency ValueFormat = "currency"
	FormatPercent  ValueFormat = "percent"
	FormatRatio    ValueFormat = "ratio"
	FormatInteger  ValueFormat = "integer"
	FormatText     ValueFormat = "text"
)

type MetricDefinition struct {
	Key         string       `json:"key"`
	EnglishName string       `json:"english_name"`
	Tooltip     string       `json:"tooltip"`
	Group       MetricGroup  `json:"group"`
	Source      MetricSource `json:"source"`
	ValueFormat ValueFormat  `json:"value_format"`
}

var metricCatalog = []MetricDefinition{
	{Key: "Stalna imovina", EnglishName: "Fixed Assets", Tooltip: "Long-term assets held by the company.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Nematerijalna ulaganja", EnglishName: "Intangible Assets", Tooltip: "Non-physical assets such as licenses and software.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Nekretnine, postrojenja, oprema i bioloska sredstva", EnglishName: "Property, Plant, Equipment and Biological Assets", Tooltip: "Tangible operating and biological assets.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Obrtna imovina", EnglishName: "Current Assets", Tooltip: "Assets expected to be realized within one year.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Zalihe", EnglishName: "Inventories", Tooltip: "Goods and materials held for sale or production.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Potrazivanja", EnglishName: "Receivables", Tooltip: "Amounts owed to the company by customers and others.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Gotovinski ekvivalenti i gotovina", EnglishName: "Cash and Cash Equivalents", Tooltip: "Cash on hand and readily available cash equivalents.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Ukupna aktiva", EnglishName: "Total Assets", Tooltip: "The total value of the company's assets.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Kapital", EnglishName: "Equity", Tooltip: "The residual value of assets after liabilities.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Osnovni kapital", EnglishName: "Share Capital", Tooltip: "Registered capital contributed by owners.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Nerasporedjeni dobitak", EnglishName: "Retained Earnings", Tooltip: "Accumulated profit not distributed to owners.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Gubitak", EnglishName: "Loss", Tooltip: "Accumulated or current reported loss.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Dugorocna rezervisanja", EnglishName: "Long-term Provisions", Tooltip: "Provisions for obligations expected beyond one year.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Obaveze", EnglishName: "Liabilities", Tooltip: "Amounts the company owes to third parties.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Dugorocne obaveze", EnglishName: "Long-term Liabilities", Tooltip: "Liabilities due more than one year from reporting date.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Kratkorocne obaveze", EnglishName: "Short-term Liabilities", Tooltip: "Liabilities due within one year.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Ukupna pasiva", EnglishName: "Total Equity and Liabilities", Tooltip: "Total funding represented by equity and liabilities.", Group: GroupBalanceSheet, Source: SourceSkraceni, ValueFormat: FormatCurrency},

	{Key: "Ukupni prihodi", EnglishName: "Total Revenue", Tooltip: "All revenue recognized during the period.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Poslovni prihodi", EnglishName: "Operating Revenue", Tooltip: "Revenue from the company's core business operations.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Prihodi od prodaje", EnglishName: "Sales Revenue", Tooltip: "Revenue generated from sales of goods and services.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Finansijski prihodi", EnglishName: "Financial Income", Tooltip: "Income from interest, investments and other financial items.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Ostali prihodi", EnglishName: "Other Income", Tooltip: "Income not classified as operating or financial revenue.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Ukupni rashodi", EnglishName: "Total Expenses", Tooltip: "All expenses recognized during the period.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Poslovni rashodi", EnglishName: "Operating Expenses", Tooltip: "Expenses arising from the company's core operations.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Nabavna vrednost prodate robe", EnglishName: "Cost of Goods Sold", Tooltip: "Purchase cost of goods sold during the period.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Troskovi materijala", EnglishName: "Materials Expense", Tooltip: "Costs of raw materials and other materials consumed.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Troskovi zarada, naknada i ostali licni rashodi", EnglishName: "Personnel Expenses", Tooltip: "Wages, compensation and other personnel costs.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Troskovi amortizacije i rezervisanja", EnglishName: "Depreciation and Provisions Expense", Tooltip: "Depreciation, amortization and provisions charged as expense.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Finansijski rashodi", EnglishName: "Financial Expenses", Tooltip: "Interest and other financial costs.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Ostali rashodi", EnglishName: "Other Expenses", Tooltip: "Expenses not classified as operating or financial costs.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "EBIT", EnglishName: "EBIT", Tooltip: "Earnings before interest and taxes.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "EBITDA", EnglishName: "EBITDA", Tooltip: "Earnings before interest, taxes, depreciation and amortization.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Neto rezultat", EnglishName: "Net Income", Tooltip: "Profit or loss after expenses and taxes.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Broj zaposlenih", EnglishName: "Number of Employees", Tooltip: "Reported average number of employees.", Group: GroupIncomeStatement, Source: SourceSkraceni, ValueFormat: FormatInteger},

	{Key: "Svega prilivi gotovine", EnglishName: "Total Cash Inflows", Tooltip: "Cash received from all activities during the period.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Neto priliv gotovine iz poslovnih aktivnosti", EnglishName: "Net Cash from Operating Activities", Tooltip: "Net operating cash inflow during the period.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Neto priliv gotovine iz aktivnosti investiranja", EnglishName: "Net Cash Inflow from Investing Activities", Tooltip: "Net cash inflow from investing activities.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Neto priliv gotovine iz aktivnosti finansiranja", EnglishName: "Net Cash Inflow from Financing Activities", Tooltip: "Net cash inflow from financing activities.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Svega odlivi gotovine", EnglishName: "Total Cash Outflows", Tooltip: "Cash paid across all activities during the period.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Neto odlivi gotovine iz poslovnih aktivnosti", EnglishName: "Net Cash Outflow from Operating Activities", Tooltip: "Net operating cash outflow during the period.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Neto odliv gotovine iz aktivnosti investiranja", EnglishName: "Net Cash Outflow from Investing Activities", Tooltip: "Net cash outflow from investing activities.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Neto odliv iz aktivnosti finansiranja", EnglishName: "Net Cash Outflow from Financing Activities", Tooltip: "Net cash outflow from financing activities.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Gotovina na pocetku obracunskog perioda", EnglishName: "Cash at Start of Period", Tooltip: "Cash balance at the beginning of the reporting period.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Gotovina na kraju obracunskog perioda", EnglishName: "Cash at End of Period", Tooltip: "Cash balance at the end of the reporting period.", Group: GroupCashFlow, Source: SourceSkraceni, ValueFormat: FormatCurrency},

	{Key: "Scoring", EnglishName: "Scoring", Tooltip: "Overall credit score assigned to the company.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatText},
	{Key: "Kreditni limit", EnglishName: "Credit Limit", Tooltip: "Indicative maximum credit exposure for the company.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Opsti racio likvidnosti (Acid test)", EnglishName: "Current Ratio (Acid Test)", Tooltip: "Ability to cover short-term liabilities with liquid current assets.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatRatio},
	{Key: "Rigorozni racio likvidnosti", EnglishName: "Quick Ratio", Tooltip: "Ability to cover short-term liabilities excluding inventory.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatRatio},
	{Key: "Koeficijent zaduzenosti", EnglishName: "Debt Ratio", Tooltip: "Share of assets financed by debt.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatPercent},
	{Key: "Koeficijent finansijske stabilnosti", EnglishName: "Financial Stability Ratio", Tooltip: "Relationship between stable funding and long-term assets.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatRatio},
	{Key: "Stopa prinosa na ukupna poslovna sredstva", EnglishName: "Return on Total Assets", Tooltip: "Return generated relative to total operating assets.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatPercent},
	{Key: "Stopa prinosa na sopstvena poslovna sredstva", EnglishName: "Return on Equity", Tooltip: "Return generated relative to the company's own funds.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatPercent},
	{Key: "Prosecan broj dana naplate potrazivanja", EnglishName: "Average Receivables Collection Period", Tooltip: "Average number of days needed to collect receivables.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatRatio},
	{Key: "Prosecan broj dana trajanja jednog obrta zaliha", EnglishName: "Average Inventory Days", Tooltip: "Average number of days inventory is held per turnover.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatRatio},
	{Key: "Prihodi po zaposlenom", EnglishName: "Revenue per Employee", Tooltip: "Revenue generated for each employee.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Neto rezultat po zaposlenom", EnglishName: "Net Income per Employee", Tooltip: "Net result attributable to each employee.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Kapital po zaposlenom", EnglishName: "Equity per Employee", Tooltip: "Company equity allocated per employee.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "Aktiva po zaposlenom", EnglishName: "Assets per Employee", Tooltip: "Company assets allocated per employee.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatCurrency},
	{Key: "EBITDA margin", EnglishName: "EBITDA Margin", Tooltip: "EBITDA as a share of revenue.", Group: GroupRatiosCredit, Source: SourceSkraceni, ValueFormat: FormatPercent},
	{Key: "Neto dug / EBITDA", EnglishName: "Net Debt to EBITDA", Tooltip: "Net debt relative to EBITDA, a measure of leverage and repayment capacity.", Group: GroupRatiosCredit, Source: SourceKompletni2021, ValueFormat: FormatRatio},

	{Key: "Ownership", EnglishName: "Ownership", Tooltip: "Owners and their reported ownership shares.", Group: GroupOwnershipGovernance, Source: SourceNetwork, ValueFormat: FormatText},
	{Key: "Directors", EnglishName: "Directors", Tooltip: "Company directors and registered representatives.", Group: GroupOwnershipGovernance, Source: SourceNetwork, ValueFormat: FormatText},
	{Key: "Related Entities", EnglishName: "Related Entities", Tooltip: "Related companies and other connected entities.", Group: GroupOwnershipGovernance, Source: SourceNetwork, ValueFormat: FormatText},

	{Key: "Velicina", EnglishName: "Company Size", Tooltip: "Reported classification of the company's size.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatText},
	{Key: "Apsolutni racio likvidnosti", EnglishName: "Cash Ratio", Tooltip: "Cash and cash equivalents available to cover current liabilities.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Odnos obaveza i kapitala", EnglishName: "Debt-to-Equity Ratio", Tooltip: "Total liabilities relative to shareholders' equity.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Neto obrtna sredstva", EnglishName: "Net Working Capital", Tooltip: "Current assets less current liabilities.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatCurrency},
	{Key: "Koeficijent dugorocne zaduzenosti", EnglishName: "Long-term Debt Ratio", Tooltip: "Long-term debt relative to the company's funding or assets.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatPercent},
	{Key: "Koeficijent pokrica rashoda na ime kamate", EnglishName: "Interest Coverage Ratio", Tooltip: "Ability of earnings to cover interest expense.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Period naplate potrazivanja", EnglishName: "Receivables Collection Period", Tooltip: "Time taken on average to collect customer receivables.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Period prodaje zaliha", EnglishName: "Inventory Sales Period", Tooltip: "Average period required to sell inventory.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Period konverzacije zaliha u gotovinu", EnglishName: "Inventory-to-Cash Period", Tooltip: "Time required to convert inventory into cash.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Prosecno vreme placanja obaveza prema dobavljacima", EnglishName: "Average Supplier Payment Period", Tooltip: "Average time taken to pay supplier obligations.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Koeficijent obrta prosecnih obrtnih sredstava", EnglishName: "Average Current Assets Turnover", Tooltip: "Revenue generated relative to average current assets.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Stopa dobitka na prosecna obrtna sredstva", EnglishName: "Return on Average Current Assets", Tooltip: "Profit generated relative to average current assets.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatPercent},
	{Key: "Z Test", EnglishName: "Z Test", Tooltip: "Reported Z-score indicator of financial distress risk.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatRatio},
	{Key: "Objasnjenje", EnglishName: "Explanation", Tooltip: "Text explanation accompanying the reported financial indicator.", Group: GroupKompletni2021, Source: SourceKompletni2021, ValueFormat: FormatText},
}

var metricLookup = func() map[string]MetricDefinition {
	lookup := make(map[string]MetricDefinition, len(metricCatalog))
	for _, metric := range metricCatalog {
		lookup[metric.Key] = metric
	}
	return lookup
}()

// AllMetrics returns the catalog in display order.
func AllMetrics() []MetricDefinition {
	return append([]MetricDefinition(nil), metricCatalog...)
}

// LookupMetric returns the definition for a metric key.
func LookupMetric(key string) (MetricDefinition, bool) {
	metric, ok := metricLookup[key]
	return metric, ok
}

// MetricsByGroup returns catalog metrics grouped in display order.
func MetricsByGroup() map[MetricGroup][]MetricDefinition {
	groups := make(map[MetricGroup][]MetricDefinition, len(GroupOrder()))
	for _, group := range GroupOrder() {
		groups[group] = []MetricDefinition{}
	}
	for _, metric := range metricCatalog {
		groups[metric.Group] = append(groups[metric.Group], metric)
	}
	return groups
}

// GroupOrder returns the order in which metric groups should be displayed.
func GroupOrder() []MetricGroup {
	return []MetricGroup{
		GroupBalanceSheet,
		GroupIncomeStatement,
		GroupCashFlow,
		GroupRatiosCredit,
		GroupOwnershipGovernance,
		GroupKompletni2021,
	}
}

func requiresSource(categories []string, source MetricSource) bool {
	for _, category := range categories {
		if metric, ok := metricLookup[category]; ok && metric.Source == source {
			return true
		}
	}
	return false
}

func RequiresSkraceni(categories []string) bool {
	return requiresSource(categories, SourceSkraceni)
}

func RequiresKompletni(categories []string) bool {
	return requiresSource(categories, SourceKompletni2021)
}

func RequiresNetwork(categories []string) bool {
	return requiresSource(categories, SourceNetwork)
}

// BuiltInPresets returns the built-in metric selections for the UI.
func BuiltInPresets() []Preset {
	all := make([]string, 0, len(metricCatalog))
	for _, metric := range metricCatalog {
		all = append(all, metric.Key)
	}

	return []Preset{
		{
			ID: "key-metrics", Name: "Key Metrics", Currency: CurrencyEUR, BuiltIn: true,
			Categories: []string{
				"Scoring", "Kreditni limit", "Ukupni prihodi", "Poslovni prihodi", "EBITDA", "Neto rezultat",
				"Ukupna aktiva", "Kapital", "Koeficijent zaduzenosti", "EBITDA margin", "Neto dug / EBITDA",
			},
		},
		{
			ID: "ma-screening", Name: "M&A Screening", Currency: CurrencyEUR, BuiltIn: true,
			Categories: []string{
				"Scoring", "Ukupni prihodi", "EBITDA", "Neto rezultat", "Ukupna aktiva", "Kapital",
				"Obaveze", "Neto dug / EBITDA", "Ownership", "Directors", "Related Entities",
			},
		},
		{
			ID: "basic", Name: "Basic", Currency: CurrencyEUR, BuiltIn: true,
			Categories: []string{"Scoring", "Kreditni limit", "Ukupni prihodi", "Neto rezultat", "Broj zaposlenih"},
		},
		{
			ID: "financial-statements", Name: "Financial Statements", Currency: CurrencyEUR, BuiltIn: true,
			Categories: keysForGroups(GroupBalanceSheet, GroupIncomeStatement, GroupCashFlow),
		},
		{
			ID: "performance-ratios", Name: "Performance Ratios", Currency: CurrencyEUR, BuiltIn: true,
			Categories: keysForGroup(GroupRatiosCredit),
		},
		{
			ID: "all", Name: "All", Currency: CurrencyEUR, BuiltIn: true,
			Categories: all,
		},
	}
}

func keysForGroups(groups ...MetricGroup) []string {
	wanted := make(map[MetricGroup]bool, len(groups))
	for _, group := range groups {
		wanted[group] = true
	}
	keys := make([]string, 0)
	for _, metric := range metricCatalog {
		if wanted[metric.Group] {
			keys = append(keys, metric.Key)
		}
	}
	return keys
}

func keysForGroup(group MetricGroup) []string {
	return keysForGroups(group)
}
