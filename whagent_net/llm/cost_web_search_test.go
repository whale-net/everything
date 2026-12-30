package llm

import (
	"errors"
	"path/filepath"
	"testing"
)

func loadSearchPriceTable(t *testing.T, contents string) *PriceTable {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prices.json")
	writePriceTable(t, path, contents)
	table, err := LoadPriceTable(path)
	if err != nil {
		t.Fatalf("LoadPriceTable: %v", err)
	}
	return table
}

func TestResolveCost_WebSearch(t *testing.T) {
	const model = `"m": {"prompt_usd_per_million": 1, "completion_usd_per_million": 2}`
	priced := `{` + model + `, "web_search": {"usd_per_search": 0.007}}`
	unpriced := `{` + model + `}`
	provider := CostUSD(123)
	count := func(n int64) *int64 { return &n }
	// 1000 prompt + 500 completion tokens = 2000 micro-dollars.
	tokens := UsageReport{PromptTokens: 1000, CompletionTokens: 500}
	with := func(n *int64, cost *CostUSD) UsageReport {
		u := tokens
		u.WebSearchRequests, u.ProviderCostUSD = n, cost
		return u
	}

	cases := []struct {
		name          string
		table         string
		usage         UsageReport
		limit         int
		want          CostUSD
		wantEstimated bool
		wantErr       bool
	}{
		{name: "provider cost used unchanged", table: priced, usage: with(count(3), &provider), limit: 3, want: 123},
		{name: "provider cost needs no search price", table: unpriced, usage: with(count(3), &provider), limit: 3, want: 123},
		{name: "reported count", table: priced, usage: with(count(2), nil), limit: 5, want: 16000, wantEstimated: true},
		{name: "reported zero", table: priced, usage: with(count(0), nil), limit: 5, want: 2000, wantEstimated: true},
		{name: "unreported count charges the limit", table: priced, usage: with(nil, nil), limit: 3, want: 23000, wantEstimated: true},
		{name: "no search price", table: unpriced, usage: with(count(1), nil), limit: 1, wantErr: true},
		{name: "search entry without a price", table: `{` + model + `, "web_search": {}}`, usage: with(nil, nil), limit: 1, wantErr: true},
		{name: "search off", table: priced, usage: with(nil, nil), limit: 0, want: 2000, wantEstimated: true},
		{name: "search off needs no search price", table: unpriced, usage: with(nil, nil), limit: 0, want: 2000, wantEstimated: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cost, estimated, err := loadSearchPriceTable(t, tc.table).ResolveCost(tc.usage, "m", tc.limit)
			if tc.wantErr {
				var notFound *ErrSearchPriceNotFound
				if !errors.As(err, &notFound) {
					t.Fatalf("err = %v, want *ErrSearchPriceNotFound", err)
				}
			} else if err != nil {
				t.Fatalf("ResolveCost: %v", err)
			}
			if cost != tc.want || estimated != tc.wantEstimated {
				t.Errorf("ResolveCost = (%d, %v), want (%d, %v)", cost, estimated, tc.want, tc.wantEstimated)
			}
		})
	}
}

func TestLoadPriceTable_WebSearchKeyIsNotAModel(t *testing.T) {
	table := loadSearchPriceTable(t, `{"web_search": {"usd_per_search": 0.007}}`)
	var notFound *ErrPriceNotFound
	if _, err := table.Lookup("web_search"); !errors.As(err, &notFound) {
		t.Errorf("Lookup(web_search) err = %v, want *ErrPriceNotFound", err)
	}
}
