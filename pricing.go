package quadwire

import "strings"

// ModelPrice specifies per-million-token USD pricing for a model, with optional
// long-context multiplier when input tokens exceed LongContextThreshold.
type ModelPrice struct {
	InputPer1M            float64
	OutputPer1M           float64
	CachedReadPer1M       float64
	CachedWritePer1M      float64
	ReasoningPer1M        float64
	LongContextThreshold  int
	LongContextMultiplier float64
}

// PricingTable maps model names or prefixes (lowercase) to ModelPrice entries.
type PricingTable map[string]ModelPrice

// DefaultPricingTable returns a baseline pricing table for common frontier models.
func DefaultPricingTable() PricingTable {
	return PricingTable{
		"gpt-4o":            {InputPer1M: 2.50, OutputPer1M: 10.00, CachedReadPer1M: 1.25},
		"gpt-4o-mini":       {InputPer1M: 0.15, OutputPer1M: 0.60, CachedReadPer1M: 0.075},
		"gpt-5":             {InputPer1M: 1.25, OutputPer1M: 10.00, CachedReadPer1M: 0.125},
		"claude-sonnet-4":   {InputPer1M: 3.00, OutputPer1M: 15.00, CachedReadPer1M: 0.30, CachedWritePer1M: 3.75, LongContextThreshold: 200000, LongContextMultiplier: 2.0},
		"claude-opus-4":     {InputPer1M: 15.00, OutputPer1M: 75.00, CachedReadPer1M: 1.50, CachedWritePer1M: 18.75},
		"claude-haiku-4":    {InputPer1M: 0.80, OutputPer1M: 4.00, CachedReadPer1M: 0.08, CachedWritePer1M: 1.00},
		"gemini-2.5-pro":    {InputPer1M: 1.25, OutputPer1M: 10.00, CachedReadPer1M: 0.31, LongContextThreshold: 200000, LongContextMultiplier: 2.0},
		"gemini-2.5-flash":  {InputPer1M: 0.15, OutputPer1M: 0.60, CachedReadPer1M: 0.0375},
		"deepseek-chat":     {InputPer1M: 0.27, OutputPer1M: 1.10, CachedReadPer1M: 0.07},
		"deepseek-reasoner": {InputPer1M: 0.55, OutputPer1M: 2.19, CachedReadPer1M: 0.14},
		"qwen":              {InputPer1M: 0.30, OutputPer1M: 1.20, CachedReadPer1M: 0.06},
		"doubao":            {InputPer1M: 0.20, OutputPer1M: 0.80, CachedReadPer1M: 0.04},
		"minimax":           {InputPer1M: 0.30, OutputPer1M: 1.20, CachedReadPer1M: 0.06},
		"glm":               {InputPer1M: 0.40, OutputPer1M: 1.60, CachedReadPer1M: 0.08},
		"kimi":              {InputPer1M: 0.50, OutputPer1M: 2.00, CachedReadPer1M: 0.10},
	}
}

func lookupModelPrice(table PricingTable, model string) (ModelPrice, bool) {
	if len(table) == 0 || model == "" {
		return ModelPrice{}, false
	}
	low := strings.ToLower(strings.TrimSpace(model))
	if p, ok := table[low]; ok {
		return p, true
	}
	bestLen := 0
	var best ModelPrice
	for k, p := range table {
		lk := strings.ToLower(k)
		if strings.HasPrefix(low, lk) && len(lk) > bestLen {
			bestLen = len(lk)
			best = p
		}
	}
	return best, bestLen > 0
}

// CalculateCost computes USD request cost from table and observed Usage.
func CalculateCost(table PricingTable, model string, u Usage) float64 {
	if !u.Counted {
		return 0
	}
	p, ok := lookupModelPrice(table, model)
	if !ok {
		return 0
	}
	mult := 1.0
	if p.LongContextThreshold > 0 && u.Prompt > p.LongContextThreshold && p.LongContextMultiplier > 0 {
		mult = p.LongContextMultiplier
	}
	uncachedInput := u.Prompt - u.CachedRead
	if uncachedInput < 0 {
		uncachedInput = 0
	}
	inCost := float64(uncachedInput) * p.InputPer1M * mult / 1_000_000
	readRate := p.CachedReadPer1M
	if readRate == 0 {
		readRate = p.InputPer1M
	}
	cacheReadCost := float64(u.CachedRead) * readRate * mult / 1_000_000
	cacheWriteCost := float64(u.CachedWrite) * p.CachedWritePer1M * mult / 1_000_000
	outRate := p.OutputPer1M
	outCost := float64(u.Completion) * outRate * mult / 1_000_000
	reasonCost := 0.0
	if p.ReasoningPer1M > 0 && u.Reasoning > 0 {
		reasonCost = float64(u.Reasoning) * p.ReasoningPer1M * mult / 1_000_000
	}
	return inCost + cacheReadCost + cacheWriteCost + outCost + reasonCost
}
