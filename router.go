package quadwire

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
)

// Candidate configures one upstream endpoint, protocol/dialect, credentials,
// model allowlist/rewriting, and failover priority/weight.
type Candidate struct {
	Name       string
	BaseURL    string
	Proto      string
	Dialect    string
	APIKey     string
	Headers    http.Header
	Models     []string
	ModelMap   map[string]string
	Priority   int
	Weight     int
	APIVersion string
	Bedrock    *BedrockAuth
	Vertex     *VertexAuth

	vertexTok  *vertexTokenProvider
	cachedHost string
	lowModels  []string
}

func normalizeCandidate(c Candidate) *Candidate {
	cp := c
	if cp.BaseURL == "" {
		cp.BaseURL = "https://api.openai.com"
	}
	cp.BaseURL = strings.TrimRight(strings.TrimSpace(cp.BaseURL), "/")
	if cp.Proto == "" {
		cp.Proto = PChat
	}
	if cp.Name == "" {
		if u, err := url.Parse(cp.BaseURL); err == nil && u.Host != "" {
			cp.Name = u.Host
		} else {
			cp.Name = "upstream"
		}
	}
	if cp.Weight <= 0 {
		cp.Weight = 1
	} else if cp.Weight > 32 {
		cp.Weight = 32
	}
	if len(c.Headers) > 0 {
		cp.Headers = c.Headers.Clone()
	}
	if len(c.Models) > 0 {
		cp.Models = append([]string(nil), c.Models...)
		cp.lowModels = make([]string, len(c.Models))
		for i, pat := range c.Models {
			cp.lowModels[i] = strings.ToLower(strings.TrimSpace(pat))
		}
	}
	if u, err := url.Parse(cp.BaseURL); err == nil {
		cp.cachedHost = u.Host
	}
	if len(c.ModelMap) > 0 {
		cp.ModelMap = make(map[string]string, len(c.ModelMap))
		for k, v := range c.ModelMap {
			cp.ModelMap[k] = v
		}
	}
	if c.Bedrock != nil {
		bCopy := *c.Bedrock
		cp.Bedrock = &bCopy
	}
	if c.Vertex != nil {
		vCopy := *c.Vertex
		if len(c.Vertex.CredentialsJSON) > 0 {
			vCopy.CredentialsJSON = append([]byte(nil), c.Vertex.CredentialsJSON...)
		}
		cp.Vertex = &vCopy
		if prov, err := newVertexTokenProvider(&vCopy); err == nil {
			cp.vertexTok = prov
		}
	}
	return &cp
}

func (c *Candidate) host() string {
	if c.cachedHost != "" {
		return c.cachedHost
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return ""
	}
	return u.Host
}

func isTrimmedLowerASCII(s string) bool {
	if s != "" && (s[0] <= ' ' || s[len(s)-1] <= ' ') {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func matchModelPatternLower(p, model string) bool {
	if p == "" || p == "*" {
		return true
	}
	m := model
	if !isTrimmedLowerASCII(m) {
		m = strings.ToLower(strings.TrimSpace(m))
	}
	if strings.HasPrefix(p, "*") && strings.HasSuffix(p, "*") && len(p) > 2 {
		return strings.Contains(m, p[1:len(p)-1])
	}
	if strings.HasPrefix(p, "*") {
		return strings.HasSuffix(m, p[1:])
	}
	if strings.HasSuffix(p, "*") {
		return strings.HasPrefix(m, p[:len(p)-1])
	}
	return p == m
}

func matchModelPattern(pattern, model string) bool {
	p := pattern
	if !isTrimmedLowerASCII(p) {
		p = strings.ToLower(strings.TrimSpace(p))
	}
	return matchModelPatternLower(p, model)
}

func (c *Candidate) matchesModel(model string) bool {
	if len(c.Models) == 0 || model == "" {
		return true
	}
	if len(c.lowModels) == len(c.Models) {
		for _, pat := range c.lowModels {
			if matchModelPatternLower(pat, model) {
				return true
			}
		}
		return false
	}
	for _, pat := range c.Models {
		if matchModelPattern(pat, model) {
			return true
		}
	}
	return false
}

func (c *Candidate) resolveModel(model string) string {
	if len(c.ModelMap) == 0 {
		return model
	}
	if mapped, ok := c.ModelMap[model]; ok && mapped != "" {
		return mapped
	}
	for k, v := range c.ModelMap {
		if strings.EqualFold(k, model) && v != "" {
			return v
		}
	}
	if wildcard, ok := c.ModelMap["*"]; ok && wildcard != "" {
		return wildcard
	}
	return model
}

type priorityTier struct {
	priority    int
	cands       []*Candidate
	weighted    []*Candidate
	weightedIdx []int
	cursor      atomic.Uint64
}

type candidateRouter struct {
	tiers      []*priorityTier
	totalCands int
}

func newCandidateRouter(in []Candidate) *candidateRouter {
	if len(in) == 0 {
		return &candidateRouter{}
	}
	byPrio := make(map[int][]*Candidate)
	var prios []int
	for _, raw := range in {
		c := normalizeCandidate(raw)
		if _, ok := byPrio[c.Priority]; !ok {
			prios = append(prios, c.Priority)
		}
		byPrio[c.Priority] = append(byPrio[c.Priority], c)
	}
	sort.Ints(prios)
	tiers := make([]*priorityTier, 0, len(prios))
	total := 0
	for _, p := range prios {
		cs := byPrio[p]
		total += len(cs)
		var weighted []*Candidate
		var weightedIdx []int
		for idx, c := range cs {
			for range c.Weight {
				weighted = append(weighted, c)
				weightedIdx = append(weightedIdx, idx)
			}
		}
		tiers = append(tiers, &priorityTier{
			priority:    p,
			cands:       cs,
			weighted:    weighted,
			weightedIdx: weightedIdx,
		})
	}
	return &candidateRouter{tiers: tiers, totalCands: total}
}

func (r *candidateRouter) primary() *Candidate {
	if r == nil || len(r.tiers) == 0 || len(r.tiers[0].cands) == 0 {
		return nil
	}
	return r.tiers[0].cands[0]
}

func (r *candidateRouter) selectFor(model string, isShunned func(host string) bool) []*Candidate {
	if r == nil || len(r.tiers) == 0 {
		return nil
	}
	healthy := make([]*Candidate, 0, r.totalCands)
	var shunned []*Candidate
	for _, tier := range r.tiers {
		wlen := len(tier.weighted)
		if wlen == 0 {
			continue
		}
		start := int((tier.cursor.Add(1) - 1) % uint64(wlen))
		var seenStack [32]bool
		seen := seenStack[:]
		if len(tier.cands) > len(seenStack) {
			seen = make([]bool, len(tier.cands))
		}
		for step := range wlen {
			pos := (start + step) % wlen
			candIdx := tier.weightedIdx[pos]
			if seen[candIdx] {
				continue
			}
			seen[candIdx] = true
			c := tier.weighted[pos]
			if !c.matchesModel(model) {
				continue
			}
			if isShunned != nil && isShunned(c.host()) {
				shunned = append(shunned, c)
			} else {
				healthy = append(healthy, c)
			}
		}
	}
	if len(shunned) > 0 {
		healthy = append(healthy, shunned...)
	}
	return healthy
}

// rewriteJSONModel splices a replacement top-level "model" JSON string field
// directly without unmarshaling the full request body.
func rewriteJSONModel(body []byte, newModel string) []byte {
	if newModel == "" || len(body) == 0 {
		return body
	}
	n := len(body)
	i := 0
	for i < n && (body[i] == ' ' || body[i] == '\t' || body[i] == '\r' || body[i] == '\n') {
		i++
	}
	if i >= n || body[i] != '{' {
		return body
	}
	depth := 0
	expectKey := false
	for i < n {
		c := body[i]
		if c == '"' {
			strStart := i
			i++
			hasEsc := false
			for i < n {
				b := body[i]
				if b == '\\' {
					hasEsc = true
					i += 2
					continue
				}
				if b == '"' {
					i++
					break
				}
				i++
			}
			if i > n {
				return body
			}
			strEnd := i
			if depth == 1 && expectKey {
				var key string
				if !hasEsc {
					key = string(body[strStart+1 : strEnd-1])
				} else if json.Unmarshal(body[strStart:strEnd], &key) != nil {
					key = ""
				}
				for i < n && (body[i] == ' ' || body[i] == '\t' || body[i] == '\r' || body[i] == '\n') {
					i++
				}
				if i < n && body[i] == ':' {
					i++
					for i < n && (body[i] == ' ' || body[i] == '\t' || body[i] == '\r' || body[i] == '\n') {
						i++
					}
					if key == "model" && i < n && body[i] == '"' {
						valStart := i
						i++
						for i < n {
							b := body[i]
							if b == '\\' {
								i += 2
								continue
							}
							if b == '"' {
								i++
								break
							}
							i++
						}
						valEnd := i
						if valEnd <= n {
							out := make([]byte, 0, len(body)-(valEnd-valStart)+len(newModel)+2)
							out = append(out, body[:valStart]...)
							out = appendJSONString(out, newModel)
							out = append(out, body[valEnd:]...)
							return out
						}
						return body
					}
					expectKey = false
					continue
				}
				expectKey = false
				continue
			}
			expectKey = false
			continue
		}
		switch c {
		case '{':
			depth++
			if depth == 1 {
				expectKey = true
			}
		case '}':
			depth--
			if depth <= 0 {
				return body
			}
			expectKey = false
		case '[':
			depth++
			expectKey = false
		case ']':
			depth--
			expectKey = false
		case ',':
			if depth == 1 {
				expectKey = true
			}
		case ' ', '\t', '\r', '\n', ':':
		default:
			if strings.IndexByte("0123456789tfn-", c) >= 0 {
				expectKey = false
			}
		}
		i++
	}
	return body
}
