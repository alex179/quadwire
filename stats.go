package quadwire

import "sync/atomic"

// GatewayStats holds an atomic snapshot of gateway traffic, failover, error,
// and token counters.
type GatewayStats struct {
	RequestsTotal    int64
	PassthroughTotal int64
	TranslateTotal   int64
	EmbedTotal       int64
	NonChatTotal     int64
	FailoversTotal   int64
	CacheHitsTotal   int64
	Errors4xx        int64
	Errors429        int64
	Errors5xx        int64
	ErrorsTransport  int64
	PromptTokens     int64
	CompletionTokens int64
	CachedReadTokens int64
	ReasoningTokens  int64
	TotalCostMicros  int64
}

type gatewayMetrics struct {
	requestsTotal    atomic.Int64
	passthroughTotal atomic.Int64
	translateTotal   atomic.Int64
	embedTotal       atomic.Int64
	nonChatTotal     atomic.Int64
	failoversTotal   atomic.Int64
	cacheHitsTotal   atomic.Int64
	errors4xx        atomic.Int64
	errors429        atomic.Int64
	errors5xx        atomic.Int64
	errorsTransport  atomic.Int64
	promptTokens     atomic.Int64
	completionTokens atomic.Int64
	cachedReadTokens atomic.Int64
	reasoningTokens  atomic.Int64
	totalCostMicros  atomic.Int64
}

func (m *gatewayMetrics) addUsage(u *Usage) {
	if u == nil || !u.Counted {
		return
	}
	if u.Prompt > 0 {
		m.promptTokens.Add(int64(u.Prompt))
	}
	if u.Completion > 0 {
		m.completionTokens.Add(int64(u.Completion))
	}
	if u.CachedRead > 0 {
		m.cachedReadTokens.Add(int64(u.CachedRead))
	}
	if u.Reasoning > 0 {
		m.reasoningTokens.Add(int64(u.Reasoning))
	}
}

func (m *gatewayMetrics) snapshot() GatewayStats {
	return GatewayStats{
		RequestsTotal:    m.requestsTotal.Load(),
		PassthroughTotal: m.passthroughTotal.Load(),
		TranslateTotal:   m.translateTotal.Load(),
		EmbedTotal:       m.embedTotal.Load(),
		NonChatTotal:     m.nonChatTotal.Load(),
		FailoversTotal:   m.failoversTotal.Load(),
		CacheHitsTotal:   m.cacheHitsTotal.Load(),
		Errors4xx:        m.errors4xx.Load(),
		Errors429:        m.errors429.Load(),
		Errors5xx:        m.errors5xx.Load(),
		ErrorsTransport:  m.errorsTransport.Load(),
		PromptTokens:     m.promptTokens.Load(),
		CompletionTokens: m.completionTokens.Load(),
		CachedReadTokens: m.cachedReadTokens.Load(),
		ReasoningTokens:  m.reasoningTokens.Load(),
		TotalCostMicros:  m.totalCostMicros.Load(),
	}
}

// Stats returns an atomic snapshot of gateway traffic, failover, error, and
// token counters.
func (g *Gateway) Stats() GatewayStats {
	if g == nil {
		return GatewayStats{}
	}
	return g.metrics.snapshot()
}
