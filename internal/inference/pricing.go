package inference

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Price is a model's price in USD per million tokens.
type Price struct {
	InputUSDPerMTok       float64 `yaml:"input_usd_per_mtok"  json:"input_usd_per_mtok"`
	OutputUSDPerMTok      float64 `yaml:"output_usd_per_mtok" json:"output_usd_per_mtok"`
	CachedInputUSDPerMTok float64 `yaml:"cached_input_usd_per_mtok,omitempty" json:"cached_input_usd_per_mtok,omitempty"`
	// ThinkingCountsAsOutput controls whether thinking tokens are priced at
	// OutputUSDPerMTok. Nil defaults to true.
	ThinkingCountsAsOutput *bool `yaml:"thinking_counts_as_output,omitempty" json:"thinking_counts_as_output,omitempty"`
}

// BoolPtr returns a pointer to v for setting optional boolean fields like
// Price.ThinkingCountsAsOutput.
func BoolPtr(v bool) *bool { return &v }

// DefaultCachedInputFactor is the default cached-input multiplier (5% of the
// normal input rate, i.e. 95% off) when CachedInputUSDPerMTok is omitted (0).
const DefaultCachedInputFactor = 0.05

// CountsThinkingAsOutput reports whether thinking tokens are priced at the
// output token rate. Nil defaults to true.
func (p Price) CountsThinkingAsOutput() bool {
	if p.ThinkingCountsAsOutput == nil {
		return true
	}
	return *p.ThinkingCountsAsOutput
}

// EffectiveCachedInputUSDPerMTok returns the cached input rate in USD per
// million tokens. When CachedInputUSDPerMTok is 0, it defaults to 5% of
// InputUSDPerMTok (95% off).
func (p Price) EffectiveCachedInputUSDPerMTok() float64 {
	if p.CachedInputUSDPerMTok > 0 {
		return p.CachedInputUSDPerMTok
	}
	return p.InputUSDPerMTok * DefaultCachedInputFactor
}

// DefaultPriceTable returns a fresh PriceTable with the default Dec 2026
// Gemini 4 and Flash-Lite shadow-pricing rates. Callers may mutate the
// returned table safely.
func DefaultPriceTable() PriceTable {
	return PriceTable{
		"gemini-4-carbon":       {InputUSDPerMTok: 4.00, OutputUSDPerMTok: 20.00, CachedInputUSDPerMTok: 0.20},
		"gemini-4-carbon-*":     {InputUSDPerMTok: 4.00, OutputUSDPerMTok: 20.00, CachedInputUSDPerMTok: 0.20},
		"gemini-4-neon":         {InputUSDPerMTok: 3.00, OutputUSDPerMTok: 15.00, CachedInputUSDPerMTok: 0.15},
		"gemini-4-neon-*":       {InputUSDPerMTok: 3.00, OutputUSDPerMTok: 15.00, CachedInputUSDPerMTok: 0.15},
		"gemini-4-hydrogen":     {InputUSDPerMTok: 1.50, OutputUSDPerMTok: 7.50, CachedInputUSDPerMTok: 0.075},
		"gemini-4-hydrogen-*":   {InputUSDPerMTok: 1.50, OutputUSDPerMTok: 7.50, CachedInputUSDPerMTok: 0.075},
		"gemini-helium":         {InputUSDPerMTok: 1.50, OutputUSDPerMTok: 7.50, CachedInputUSDPerMTok: 0.075},
		"gemini-helium-*":       {InputUSDPerMTok: 1.50, OutputUSDPerMTok: 7.50, CachedInputUSDPerMTok: 0.075},
		"gemini-3.5-flash-lite": {InputUSDPerMTok: 0.30, OutputUSDPerMTok: 2.50, CachedInputUSDPerMTok: 0.015},
		"gemini-2.5-flash-lite": {InputUSDPerMTok: 0.10, OutputUSDPerMTok: 0.40, CachedInputUSDPerMTok: 0.005},
	}
}

// PriceTable maps a model id (or trailing prefix wildcard such as
// "gemini-4-carbon-*") to its Price. Exact matches win over wildcards; among
// wildcards, the longest prefix wins. A model with no match has an unknown
// cost; there is no fallback to another model's price.
type PriceTable map[string]Price

// Cost is the priced result of one call's usage. When Known is false, USD is 0
// because the model has no configured price, not because the call was free.
type Cost struct {
	USD   float64
	Known bool
}

// Lookup finds the Price for model. Exact matches win over trailing-wildcard
// entries ("prefix*"), and the longest matching prefix wins among wildcards.
// Blank or whitespace-padded model ids never match.
func (t PriceTable) Lookup(model string) (Price, bool) {
	if len(t) == 0 || model == "" || strings.TrimSpace(model) != model {
		return Price{}, false
	}
	if p, ok := t[model]; ok {
		return p, true
	}
	var (
		bestPrefixLen int
		bestPrice     Price
		found         bool
	)
	for k, p := range t {
		if !strings.HasSuffix(k, "*") || strings.Count(k, "*") != 1 {
			continue
		}
		prefix := strings.TrimSuffix(k, "*")
		if prefix == "" || strings.TrimSpace(prefix) == "" {
			continue
		}
		if len(model) > len(prefix) && strings.HasPrefix(model, prefix) && len(prefix) > bestPrefixLen {
			bestPrefixLen = len(prefix)
			bestPrice = p
			found = true
		}
	}
	return bestPrice, found
}

// billableOutputTokens returns the output token count to bill under the Usage
// contract where OutputTokens includes ThinkingTokens. Callers must verify
// non-negative counts and ThinkingTokens <= OutputTokens first.
func billableOutputTokens(u Usage, countsThinking bool) int {
	if countsThinking {
		return u.OutputTokens
	}
	return u.OutputTokens - u.ThinkingTokens
}

// Cost prices u under model across non-cached input, cached input (95% off by
// default; disjoint from InputTokens), and output (which includes
// ThinkingTokens; thinking counts as output by default).
// A call that used no tokens spent nothing, so it is Known with USD 0 whatever
// the model. Negative token counts, ThinkingTokens > OutputTokens, or
// unlisted/invalid models yield {USD: 0, Known: false}. A nil or empty table
// prices nothing.
func (t PriceTable) Cost(model string, u Usage) Cost {
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.ThinkingTokens < 0 || u.CacheReadTokens < 0 ||
		u.ThinkingTokens > u.OutputTokens {
		return Cost{USD: 0, Known: false}
	}
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.ThinkingTokens == 0 && u.CacheReadTokens == 0 {
		return Cost{USD: 0, Known: true}
	}
	p, ok := t.Lookup(model)
	if !ok {
		return Cost{USD: 0, Known: false}
	}
	if err := p.validate(); err != nil {
		return Cost{USD: 0, Known: false}
	}
	billableOutput := billableOutputTokens(u, p.CountsThinkingAsOutput())
	usd := float64(u.InputTokens)*p.InputUSDPerMTok/1_000_000 +
		float64(billableOutput)*p.OutputUSDPerMTok/1_000_000
	if u.CacheReadTokens > 0 {
		usd += float64(u.CacheReadTokens) * p.EffectiveCachedInputUSDPerMTok() / 1_000_000
	}
	return Cost{USD: usd, Known: true}
}

// Validate rejects empty, blank, whitespace-padded, or malformed wildcard
// model ids, and prices that are negative, NaN, or infinite (a table built in
// code bypasses UnmarshalYAML). Errors name the offending model id. Keys are
// checked in sorted order so the reported error is deterministic.
func (t PriceTable) Validate() error {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "" {
			return errors.New("pricing: model id must not be empty")
		}
		if strings.TrimSpace(k) != k {
			return fmt.Errorf("pricing: model id %q has leading or trailing whitespace", k)
		}
		if strings.Contains(k, "*") {
			if !strings.HasSuffix(k, "*") || strings.Count(k, "*") != 1 {
				return fmt.Errorf("pricing: model id %q may only use a single trailing wildcard *", k)
			}
			prefix := strings.TrimSuffix(k, "*")
			if strings.TrimSpace(prefix) == "" {
				return fmt.Errorf("pricing: model id %q wildcard prefix must not be empty", k)
			}
		}
		if err := t[k].validate(); err != nil {
			return fmt.Errorf("pricing: model %q: %w", k, err)
		}
	}
	return nil
}

func (p Price) validate() error {
	for _, f := range []struct {
		name string
		v    float64
	}{
		{"input_usd_per_mtok", p.InputUSDPerMTok},
		{"output_usd_per_mtok", p.OutputUSDPerMTok},
		{"cached_input_usd_per_mtok", p.CachedInputUSDPerMTok},
	} {
		if math.IsNaN(f.v) || math.IsInf(f.v, 0) {
			return fmt.Errorf("%s must be a finite number", f.name)
		}
		if f.v < 0 {
			return fmt.Errorf("%s must not be negative", f.name)
		}
	}
	return nil
}

// UnmarshalYAML decodes a Price, requiring input and output rates and rejecting
// negative, NaN, and infinite values. CachedInputUSDPerMTok and
// ThinkingCountsAsOutput are optional; when omitted, cached input defaults to
// 95% off input and thinking tokens count as output.
func (p *Price) UnmarshalYAML(node *yaml.Node) error {
	var raw struct {
		Input                  *float64 `yaml:"input_usd_per_mtok"`
		Output                 *float64 `yaml:"output_usd_per_mtok"`
		CachedInput            *float64 `yaml:"cached_input_usd_per_mtok"`
		ThinkingCountsAsOutput *bool    `yaml:"thinking_counts_as_output"`
	}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	if raw.Input == nil || raw.Output == nil {
		return errors.New("pricing entry needs input_usd_per_mtok and output_usd_per_mtok")
	}
	candidate := Price{
		InputUSDPerMTok:        *raw.Input,
		OutputUSDPerMTok:       *raw.Output,
		ThinkingCountsAsOutput: raw.ThinkingCountsAsOutput,
	}
	if raw.CachedInput != nil {
		candidate.CachedInputUSDPerMTok = *raw.CachedInput
	}
	if err := candidate.validate(); err != nil {
		return err
	}
	*p = candidate
	return nil
}
