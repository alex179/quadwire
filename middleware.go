package quadwire

import (
	"context"
	"net/http"
	"strings"
)

// GuardrailRejection describes why a request or response was blocked by a Guardrail.
type GuardrailRejection struct {
	StatusCode int
	ErrType    string
	Message    string
}

// Guardrail validates or transforms requests before upstream dispatch and
// responses before delivery to callers.
type Guardrail interface {
	CheckRequest(ctx context.Context, req *Request, httpReq *http.Request) *GuardrailRejection
	CheckResponse(ctx context.Context, resp *Resp) *GuardrailRejection
}

// piiRedactGuardrail masks emails, phone numbers, and common API keys in
// incoming Request text before forwarding upstream.
type piiRedactGuardrail struct{}

// NewPIIRedactGuardrail returns a Guardrail that redacts emails, phone
// numbers, and API credentials (`sk-...`, `AKIA...`) from Request text parts.
func NewPIIRedactGuardrail() Guardrail { return piiRedactGuardrail{} }

func (piiRedactGuardrail) CheckRequest(_ context.Context, req *Request, _ *http.Request) *GuardrailRejection {
	if req == nil {
		return nil
	}
	for i := range req.System {
		if req.System[i].Text != "" {
			req.System[i].Text = redactPIIString(req.System[i].Text)
		}
	}
	for i := range req.Messages {
		for j := range req.Messages[i].Parts {
			if req.Messages[i].Parts[j].Text != "" {
				req.Messages[i].Parts[j].Text = redactPIIString(req.Messages[i].Parts[j].Text)
			}
		}
	}
	return nil
}

func (piiRedactGuardrail) CheckResponse(_ context.Context, _ *Resp) *GuardrailRejection { return nil }

func redactPIIString(s string) string {
	// Fast exit when string cannot contain email, key prefix, or digit runs.
	hasCandidate := false
	digitRun := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '@' {
			hasCandidate = true
			break
		}
		if (c == 's' && i+4 < len(s) && s[i:i+3] == "sk-") ||
			(c == 'A' && i+10 < len(s) && s[i:i+4] == "AKIA") {
			hasCandidate = true
			break
		}
		if c >= '0' && c <= '9' {
			digitRun++
			if digitRun >= 7 {
				hasCandidate = true
				break
			}
		} else if c != '-' && c != ' ' {
			digitRun = 0
		}
	}
	if !hasCandidate {
		return s
	}

	words := strings.Split(s, " ")
	changed := false
	for idx, tok := range words {
		clean := strings.Trim(tok, ",.;:!?()[]{}\"'")
		if clean == "" {
			continue
		}
		prefix := tok[:strings.Index(tok, clean)]
		suffix := tok[len(prefix)+len(clean):]
		var rep string
		switch {
		case strings.HasPrefix(clean, "sk-") && len(clean) >= 12:
			rep = "[REDACTED_KEY]"
		case strings.HasPrefix(clean, "AKIA") && len(clean) >= 16:
			rep = "[REDACTED_KEY]"
		case isEmailLike(clean):
			rep = "[REDACTED_EMAIL]"
		case isPhoneLike(clean):
			rep = "[REDACTED_PHONE]"
		}
		if rep != "" {
			words[idx] = prefix + rep + suffix
			changed = true
		}
	}
	if !changed {
		return s
	}
	return strings.Join(words, " ")
}

func isEmailLike(s string) bool {
	at := strings.IndexByte(s, '@')
	if at <= 0 || at >= len(s)-3 {
		return false
	}
	domain := s[at+1:]
	dot := strings.IndexByte(domain, '.')
	return dot > 0 && dot < len(domain)-1
}

func isPhoneLike(s string) bool {
	digits := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			digits++
		} else if c != '-' && c != '+' && c != '(' && c != ')' {
			return false
		}
	}
	return digits >= 10 && digits <= 15
}

type promptInjectionGuardrail struct {
	patterns []string
}

// NewPromptInjectionGuardrail blocks incoming requests whose text contains any
// disallowed case-insensitive substring pattern.
func NewPromptInjectionGuardrail(patterns []string) Guardrail {
	low := make([]string, 0, len(patterns))
	for _, p := range patterns {
		if t := strings.ToLower(strings.TrimSpace(p)); t != "" {
			low = append(low, t)
		}
	}
	return &promptInjectionGuardrail{patterns: low}
}

func (g *promptInjectionGuardrail) CheckRequest(_ context.Context, req *Request, _ *http.Request) *GuardrailRejection {
	if req == nil || len(g.patterns) == 0 {
		return nil
	}
	checkText := func(txt string) *GuardrailRejection {
		if txt == "" {
			return nil
		}
		low := strings.ToLower(txt)
		for _, pat := range g.patterns {
			if strings.Contains(low, pat) {
				return &GuardrailRejection{
					StatusCode: http.StatusBadRequest,
					ErrType:    "policy_violation",
					Message:    "request blocked by guardrail policy",
				}
			}
		}
		return nil
	}
	for _, p := range req.System {
		if rej := checkText(p.Text); rej != nil {
			return rej
		}
	}
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if rej := checkText(p.Text); rej != nil {
				return rej
			}
		}
	}
	return nil
}

func (g *promptInjectionGuardrail) CheckResponse(_ context.Context, _ *Resp) *GuardrailRejection {
	return nil
}

type modelAllowlistGuardrail struct {
	patterns []string
}

// NewModelAllowlistGuardrail restricts requests to models matching one of the
// glob patterns (e.g. "gpt-4o*", "claude-*").
func NewModelAllowlistGuardrail(patterns []string) Guardrail {
	return &modelAllowlistGuardrail{patterns: append([]string(nil), patterns...)}
}

func (g *modelAllowlistGuardrail) CheckRequest(_ context.Context, req *Request, _ *http.Request) *GuardrailRejection {
	if req == nil || req.Model == "" || len(g.patterns) == 0 {
		return nil
	}
	for _, pat := range g.patterns {
		if matchModelPattern(pat, req.Model) {
			return nil
		}
	}
	return &GuardrailRejection{
		StatusCode: http.StatusForbidden,
		ErrType:    "permission_error",
		Message:    "model is not allowed by gateway policy: " + req.Model,
	}
}

func (g *modelAllowlistGuardrail) CheckResponse(_ context.Context, _ *Resp) *GuardrailRejection {
	return nil
}

func runRequestGuardrails(ctx context.Context, gs []Guardrail, req *Request, httpReq *http.Request) *GuardrailRejection {
	for _, gr := range gs {
		if gr == nil {
			continue
		}
		if rej := gr.CheckRequest(ctx, req, httpReq); rej != nil {
			return rej
		}
	}
	return nil
}

func runResponseGuardrails(ctx context.Context, gs []Guardrail, resp *Resp) *GuardrailRejection {
	for _, gr := range gs {
		if gr == nil {
			continue
		}
		if rej := gr.CheckResponse(ctx, resp); rej != nil {
			return rej
		}
	}
	return nil
}
