package inference

import (
	"math"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func testTable() PriceTable {
	return PriceTable{
		"claude-sonnet-5.5": {InputUSDPerMTok: 3, OutputUSDPerMTok: 15},
		"cheap":             {InputUSDPerMTok: 0.8, OutputUSDPerMTok: 4},
	}
}

func TestPriceTable_Cost_Known(t *testing.T) {
	got := testTable().Cost("claude-sonnet-5.5", Usage{InputTokens: 1000, OutputTokens: 500})
	want := float64(1000)*3/1_000_000 + float64(500)*15/1_000_000
	if !got.Known || got.USD != want {
		t.Errorf("Cost = %+v, want {USD:%v Known:true}", got, want)
	}
	if math.Abs(got.USD-0.0105) > 1e-12 {
		t.Errorf("USD = %v, want ~0.0105", got.USD)
	}
}

func TestPriceTable_Cost_UsesPerModelPrice(t *testing.T) {
	u := Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}
	if got := testTable().Cost("cheap", u); !got.Known || got.USD != 4.8 {
		t.Errorf("cheap Cost = %+v, want 4.8 known", got)
	}
}

func TestPriceTable_Cost_UnknownModel(t *testing.T) {
	u := Usage{InputTokens: 10, OutputTokens: 10}
	for _, model := range []string{"claude-haiku-4.5", "", "Claude-Sonnet-5.5", " claude-sonnet-5.5", "claude-sonnet-5.5 "} {
		got := testTable().Cost(model, u)
		if got.Known || got.USD != 0 {
			t.Errorf("Cost(%q) = %+v, want {0 false} (exact-id lookup only)", model, got)
		}
	}
}

func TestPriceTable_Cost_NilAndEmptyTable(t *testing.T) {
	u := Usage{InputTokens: 1, OutputTokens: 1}
	for name, tbl := range map[string]PriceTable{"nil": nil, "empty": {}} {
		if got := tbl.Cost("claude-sonnet-5.5", u); got.Known || got.USD != 0 {
			t.Errorf("%s table: Cost = %+v, want {0 false}", name, got)
		}
	}
}

func TestPriceTable_Cost_NoTokensIsKnownZero(t *testing.T) {
	for _, model := range []string{"claude-sonnet-5.5", "unlisted", ""} {
		for name, tbl := range map[string]PriceTable{"table": testTable(), "nil": nil} {
			got := tbl.Cost(model, Usage{})
			if !got.Known || got.USD != 0 {
				t.Errorf("%s Cost(%q, 0 tokens) = %+v, want {0 true}", name, model, got)
			}
		}
	}
}

func TestPriceTable_Cost_OneSidedTokensNeedPrice(t *testing.T) {
	if got := testTable().Cost("unlisted", Usage{OutputTokens: 1}); got.Known {
		t.Errorf("Cost = %+v, want unknown", got)
	}
	if got := testTable().Cost("claude-sonnet-5.5", Usage{InputTokens: 1_000_000}); !got.Known || got.USD != 3 {
		t.Errorf("Cost = %+v, want {3 true}", got)
	}
}

func TestPriceTable_ThinkingOrCacheOnlyUnlistedIsUnknown(t *testing.T) {
	for name, u := range map[string]Usage{
		"thinking_only":   {ThinkingTokens: 50},
		"cache_read_only": {CacheReadTokens: 100},
	} {
		t.Run(name, func(t *testing.T) {
			got := PriceTable{}.Cost("unlisted-model", u)
			if got.Known || got.USD != 0 {
				t.Errorf("Cost(%q, %+v) = %+v, want {USD:0 Known:false}", "unlisted-model", u, got)
			}
		})
	}
}

func TestPrice_UnmarshalYAML(t *testing.T) {
	tests := []struct {
		name    string
		doc     string
		want    Price
		wantErr string
	}{
		{"ok", "input_usd_per_mtok: 3\noutput_usd_per_mtok: 15\n", Price{InputUSDPerMTok: 3, OutputUSDPerMTok: 15}, ""},
		{"zero is allowed", "input_usd_per_mtok: 0\noutput_usd_per_mtok: 0\n", Price{InputUSDPerMTok: 0, OutputUSDPerMTok: 0}, ""},
		{"fractional", "input_usd_per_mtok: 0.25\noutput_usd_per_mtok: 1.25\n", Price{InputUSDPerMTok: 0.25, OutputUSDPerMTok: 1.25}, ""},
		{"cached and thinking false", "input_usd_per_mtok: 4\noutput_usd_per_mtok: 20\ncached_input_usd_per_mtok: 0.2\nthinking_counts_as_output: false\n", Price{InputUSDPerMTok: 4, OutputUSDPerMTok: 20, CachedInputUSDPerMTok: 0.2, ThinkingCountsAsOutput: BoolPtr(false)}, ""},
		{"missing input", "output_usd_per_mtok: 15\n", Price{}, "input_usd_per_mtok and output_usd_per_mtok"},
		{"missing output", "input_usd_per_mtok: 3\n", Price{}, "input_usd_per_mtok and output_usd_per_mtok"},
		{"empty mapping", "{}\n", Price{}, "input_usd_per_mtok and output_usd_per_mtok"},
		{"negative input", "input_usd_per_mtok: -1\noutput_usd_per_mtok: 15\n", Price{}, "negative"},
		{"negative output", "input_usd_per_mtok: 3\noutput_usd_per_mtok: -0.5\n", Price{}, "negative"},
		{"negative cached", "input_usd_per_mtok: 3\noutput_usd_per_mtok: 15\ncached_input_usd_per_mtok: -0.1\n", Price{}, "negative"},
		{"nan", "input_usd_per_mtok: .nan\noutput_usd_per_mtok: 15\n", Price{}, "finite"},
		{"nan cached", "input_usd_per_mtok: 3\noutput_usd_per_mtok: 15\ncached_input_usd_per_mtok: .nan\n", Price{}, "finite"},
		{"inf", "input_usd_per_mtok: 3\noutput_usd_per_mtok: .inf\n", Price{}, "finite"},
		{"inf cached", "input_usd_per_mtok: 3\noutput_usd_per_mtok: 15\ncached_input_usd_per_mtok: .inf\n", Price{}, "finite"},
		{"neg inf", "input_usd_per_mtok: -.inf\noutput_usd_per_mtok: 15\n", Price{}, "finite"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p Price
			err := yaml.Unmarshal([]byte(tt.doc), &p)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if p.InputUSDPerMTok != tt.want.InputUSDPerMTok ||
				p.OutputUSDPerMTok != tt.want.OutputUSDPerMTok ||
				p.CachedInputUSDPerMTok != tt.want.CachedInputUSDPerMTok ||
				(p.ThinkingCountsAsOutput == nil) != (tt.want.ThinkingCountsAsOutput == nil) ||
				(p.ThinkingCountsAsOutput != nil && *p.ThinkingCountsAsOutput != *tt.want.ThinkingCountsAsOutput) {
				t.Errorf("Price = %+v, want %+v", p, tt.want)
			}
		})
	}
}

func TestPriceTable_UnmarshalYAML_Map(t *testing.T) {
	doc := "m1:\n  input_usd_per_mtok: 3\n  output_usd_per_mtok: 15\nm2:\n  input_usd_per_mtok: 1\n  output_usd_per_mtok: 2\n"
	var tbl PriceTable
	if err := yaml.Unmarshal([]byte(doc), &tbl); err != nil {
		t.Fatal(err)
	}
	if len(tbl) != 2 || tbl["m1"] != (Price{InputUSDPerMTok: 3, OutputUSDPerMTok: 15}) || tbl["m2"] != (Price{InputUSDPerMTok: 1, OutputUSDPerMTok: 2}) {
		t.Errorf("table = %+v", tbl)
	}
	bad := "m1:\n  input_usd_per_mtok: 3\n"
	if err := yaml.Unmarshal([]byte(bad), &tbl); err == nil {
		t.Error("expected error for entry missing output price")
	}
}

func TestPriceTable_Validate(t *testing.T) {
	if err := testTable().Validate(); err != nil {
		t.Errorf("valid table: %v", err)
	}
	if err := PriceTable(nil).Validate(); err != nil {
		t.Errorf("nil table: %v", err)
	}
	for _, key := range []string{"", " ", " m", "m ", "\tm", "m\n", "*", "gemini-*-high", "gemini-4-**"} {
		err := PriceTable{key: {InputUSDPerMTok: 1, OutputUSDPerMTok: 1}}.Validate()
		if err == nil {
			t.Errorf("key %q: expected error", key)
		}
	}
	err := PriceTable{" padded ": {InputUSDPerMTok: 1, OutputUSDPerMTok: 1}}.Validate()
	if err == nil || !strings.Contains(err.Error(), " padded ") {
		t.Errorf("error should name the key, got %v", err)
	}
}

func TestPriceTable_Validate_RejectsBadPrices(t *testing.T) {
	// Tables built in code (not via YAML) are validated too.
	for name, p := range map[string]Price{
		"negative":        {InputUSDPerMTok: -1, OutputUSDPerMTok: 1},
		"negative_cached": {InputUSDPerMTok: 4, OutputUSDPerMTok: 20, CachedInputUSDPerMTok: -0.01},
		"nan":             {InputUSDPerMTok: math.NaN(), OutputUSDPerMTok: 1},
		"nan_cached":      {InputUSDPerMTok: 4, OutputUSDPerMTok: 20, CachedInputUSDPerMTok: math.NaN()},
		"inf":             {InputUSDPerMTok: 1, OutputUSDPerMTok: math.Inf(1)},
		"inf_cached":      {InputUSDPerMTok: 4, OutputUSDPerMTok: 20, CachedInputUSDPerMTok: math.Inf(1)},
	} {
		err := PriceTable{"m": p}.Validate()
		if err == nil || !strings.Contains(err.Error(), "m") {
			t.Errorf("%s: err = %v, want error naming m", name, err)
		}
	}
}

func TestDefaultPriceTable_Dec2026Rates(t *testing.T) {
	tbl := DefaultPriceTable()
	if err := tbl.Validate(); err != nil {
		t.Fatalf("DefaultPriceTable().Validate() = %v", err)
	}
	// Mutating returned table must not leak into subsequent calls.
	delete(tbl, "gemini-4-carbon-*")
	tbl = DefaultPriceTable()

	cases := []struct {
		model     string
		usage     Usage
		wantUSD   float64
		wantKnown bool
	}{
		{
			model:     "gemini-4-carbon-high",
			usage:     Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000, ThinkingTokens: 500_000},
			wantUSD:   4.00 + 0.20 + 20.00, // thinking is a subset of OutputTokens
			wantKnown: true,
		},
		{
			model:     "gemini-4-carbon",
			usage:     Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000},
			wantUSD:   4.00 + 20.00,
			wantKnown: true,
		},
		{
			model:     "gemini-4-neon-medium",
			usage:     Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000, ThinkingTokens: 1_000_000},
			wantUSD:   3.00 + 0.15 + 15.00,
			wantKnown: true,
		},
		{
			model:     "gemini-4-neon",
			usage:     Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000},
			wantUSD:   3.00 + 15.00,
			wantKnown: true,
		},
		{
			model:     "gemini-4-hydrogen-medium",
			usage:     Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000, ThinkingTokens: 1_000_000},
			wantUSD:   1.50 + 0.075 + 7.50,
			wantKnown: true,
		},
		{
			model:     "gemini-4-hydrogen",
			usage:     Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000},
			wantUSD:   1.50 + 7.50,
			wantKnown: true,
		},
		{
			model:     "gemini-helium-low",
			usage:     Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000},
			wantUSD:   1.50 + 0.075 + 7.50,
			wantKnown: true,
		},
		{
			model:     "gemini-helium",
			usage:     Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000},
			wantUSD:   1.50 + 7.50,
			wantKnown: true,
		},
		{
			model:     "gemini-3.5-flash-lite",
			usage:     Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000},
			wantUSD:   0.30 + 0.015 + 2.50,
			wantKnown: true,
		},
		{
			model:     "gemini-2.5-flash-lite",
			usage:     Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000},
			wantUSD:   0.10 + 0.005 + 0.40,
			wantKnown: true,
		},
		{
			model:     "gemini-unknown-x",
			usage:     Usage{InputTokens: 500, OutputTokens: 100},
			wantUSD:   0,
			wantKnown: false,
		},
		{
			model:     "gemini-4-carbon-", // empty wildcard suffix does not match
			usage:     Usage{InputTokens: 500},
			wantUSD:   0,
			wantKnown: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			got := tbl.Cost(tc.model, tc.usage)
			if got.Known != tc.wantKnown {
				t.Fatalf("Cost(%q).Known = %v, want %v (got=%+v)", tc.model, got.Known, tc.wantKnown, got)
			}
			if math.Abs(got.USD-tc.wantUSD) > 1e-12 {
				t.Errorf("Cost(%q).USD = %.12f, want %.12f", tc.model, got.USD, tc.wantUSD)
			}
		})
	}
}

func TestPriceTable_Cost_ThinkingToggleAndDefaultCachedDiscount(t *testing.T) {
	tbl := PriceTable{
		"default-thinking": {InputUSDPerMTok: 4, OutputUSDPerMTok: 20},
		"free-thinking":    {InputUSDPerMTok: 4, OutputUSDPerMTok: 20, CachedInputUSDPerMTok: 0.20, ThinkingCountsAsOutput: BoolPtr(false)},
	}
	// Realistic subset-shaped usage: 1M output includes 500k thinking; 1M cached is outside 1M input.
	u := Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000, ThinkingTokens: 500_000}

	// Default: ThinkingCountsAsOutput is true (prices full 1M output) and omitted CachedInput defaults to 95% off (5% of $4 = $0.20).
	gotDefault := tbl.Cost("default-thinking", u)
	wantDefault := 4.0 + 0.20 + 20.0
	if !gotDefault.Known || math.Abs(gotDefault.USD-wantDefault) > 1e-12 {
		t.Errorf("default-thinking Cost = %+v, want {USD:%v Known:true}", gotDefault, wantDefault)
	}

	// ThinkingCountsAsOutput: false subtracts thinking tokens from output billing (500k visible output = $10).
	gotFree := tbl.Cost("free-thinking", u)
	wantFree := 4.0 + 0.20 + 10.0
	if !gotFree.Known || math.Abs(gotFree.USD-wantFree) > 1e-12 {
		t.Errorf("free-thinking Cost = %+v, want {USD:%v Known:true}", gotFree, wantFree)
	}

	// Negative token counts or thinking > output never yield a bogus cost.
	if gotNeg := tbl.Cost("default-thinking", Usage{InputTokens: -10}); gotNeg.Known || gotNeg.USD != 0 {
		t.Errorf("negative usage Cost = %+v, want {USD:0 Known:false}", gotNeg)
	}
	if gotInvalid := tbl.Cost("default-thinking", Usage{OutputTokens: 100, ThinkingTokens: 200}); gotInvalid.Known || gotInvalid.USD != 0 {
		t.Errorf("thinking > output Cost = %+v, want {USD:0 Known:false}", gotInvalid)
	}
}

func TestPriceTable_Cost_AgyFixtureSemantics(t *testing.T) {
	tbl := DefaultPriceTable()
	// Sample from https://antigravity.google/docs/cli/headless/ (and agycli_test.go):
	// total_tokens (11072) = input_tokens (10415) + output_tokens (657);
	// thinking_tokens (616) is inside output_tokens; cache_read_tokens (8113) is outside input_tokens.
	agyJSON := Usage{InputTokens: 10415, CacheReadTokens: 8113, OutputTokens: 657, ThinkingTokens: 616}
	got := tbl.Cost("gemini-4-neon-medium", agyJSON)
	want := float64(10415)*3.0/1_000_000 + float64(8113)*0.15/1_000_000 + float64(657)*15.0/1_000_000
	if !got.Known || math.Abs(got.USD-want) > 1e-12 {
		t.Errorf("agy JSON Cost = %+v, want {USD:%.12f Known:true}", got, want)
	}

	// With ThinkingCountsAsOutput=false, only 657-616=41 visible output tokens are billed.
	tblNoThink := PriceTable{
		"gemini-4-neon-medium": {InputUSDPerMTok: 3.0, OutputUSDPerMTok: 15.0, CachedInputUSDPerMTok: 0.15, ThinkingCountsAsOutput: BoolPtr(false)},
	}
	gotNoThink := tblNoThink.Cost("gemini-4-neon-medium", agyJSON)
	wantNoThink := float64(10415)*3.0/1_000_000 + float64(8113)*0.15/1_000_000 + float64(41)*15.0/1_000_000
	if !gotNoThink.Known || math.Abs(gotNoThink.USD-wantNoThink) > 1e-12 {
		t.Errorf("agy JSON no-thinking Cost = %+v, want {USD:%.12f Known:true}", gotNoThink, wantNoThink)
	}

	// Turn 2 step_update from agy headless docs: cache_read_tokens (30214) > input_tokens (278),
	// proving cached reads are disjoint from input_tokens.
	turn2 := Usage{InputTokens: 278, CacheReadTokens: 30214, OutputTokens: 4, ThinkingTokens: 0}
	gotTurn2 := tbl.Cost("gemini-4-neon-medium", turn2)
	wantTurn2 := float64(278)*3.0/1_000_000 + float64(30214)*0.15/1_000_000 + float64(4)*15.0/1_000_000
	if !gotTurn2.Known || math.Abs(gotTurn2.USD-wantTurn2) > 1e-12 {
		t.Errorf("agy turn2 Cost = %+v, want {USD:%.12f Known:true}", gotTurn2, wantTurn2)
	}
}

func TestPriceTable_WildcardPrecedence(t *testing.T) {
	tbl := PriceTable{
		"gemini-4-*":             {InputUSDPerMTok: 1, OutputUSDPerMTok: 5},
		"gemini-4-carbon-*":      {InputUSDPerMTok: 4, OutputUSDPerMTok: 20},
		"gemini-4-carbon-custom": {InputUSDPerMTok: 9, OutputUSDPerMTok: 45},
	}
	u := Usage{InputTokens: 1_000_000}
	if got := tbl.Cost("gemini-4-carbon-custom", u); !got.Known || got.USD != 9 {
		t.Errorf("exact match should win: got %+v, want 9", got)
	}
	if got := tbl.Cost("gemini-4-carbon-high", u); !got.Known || got.USD != 4 {
		t.Errorf("longest wildcard prefix should win: got %+v, want 4", got)
	}
	if got := tbl.Cost("gemini-4-other", u); !got.Known || got.USD != 1 {
		t.Errorf("shorter wildcard should match fallback: got %+v, want 1", got)
	}
}
