package realtime

import (
	"encoding/json"
	"strings"

	qw "github.com/alex179/quadwire"
)

type wsTranslator struct {
	cProto string
	uProto string
	model  string
}

func newTranslator(cProto, uProto, model string) *wsTranslator {
	return &wsTranslator{cProto: cProto, uProto: uProto, model: model}
}

func (t *wsTranslator) ClientToUpstream(frame []byte) [][]byte {
	switch {
	case t.cProto != qw.PGemini && t.uProto == qw.PGemini:
		return t.openAIToGeminiClient(frame)
	case t.cProto == qw.PGemini && t.uProto != qw.PGemini:
		return t.geminiToOpenAIClient(frame)
	default:
		return [][]byte{frame}
	}
}

func (t *wsTranslator) UpstreamToClient(frame []byte) [][]byte {
	switch {
	case t.cProto != qw.PGemini && t.uProto == qw.PGemini:
		return t.geminiToOpenAIUpstream(frame)
	case t.cProto == qw.PGemini && t.uProto != qw.PGemini:
		return t.openAIToGeminiUpstream(frame)
	default:
		return [][]byte{frame}
	}
}

func (t *wsTranslator) openAIToGeminiClient(frame []byte) [][]byte {
	var ev struct {
		Type    string `json:"type"`
		Audio   string `json:"audio,omitempty"`
		Session *struct {
			Model        string `json:"model,omitempty"`
			Instructions string `json:"instructions,omitempty"`
		} `json:"session,omitempty"`
		Item *struct {
			Type    string `json:"type,omitempty"`
			Role    string `json:"role,omitempty"`
			CallID  string `json:"call_id,omitempty"`
			Output  string `json:"output,omitempty"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text,omitempty"`
			} `json:"content,omitempty"`
		} `json:"item,omitempty"`
	}
	if json.Unmarshal(frame, &ev) != nil {
		return nil
	}
	switch ev.Type {
	case "session.update":
		m := t.model
		if ev.Session != nil && ev.Session.Model != "" {
			m = ev.Session.Model
		}
		if m == "" {
			m = "gemini-2.5-flash"
		}
		if !strings.HasPrefix(m, "models/") {
			m = "models/" + m
		}
		setup := map[string]any{"model": m}
		if ev.Session != nil && ev.Session.Instructions != "" {
			setup["systemInstruction"] = map[string]any{
				"parts": []map[string]any{{"text": ev.Session.Instructions}},
			}
		}
		b, _ := json.Marshal(map[string]any{"setup": setup})
		return [][]byte{b}
	case "input_audio_buffer.append":
		if ev.Audio == "" {
			return nil
		}
		b, _ := json.Marshal(map[string]any{
			"realtimeInput": map[string]any{
				"mediaChunks": []map[string]any{{
					"mimeType": "audio/pcm;rate=24000",
					"data":     ev.Audio,
				}},
			},
		})
		return [][]byte{b}
	case "conversation.item.create":
		if ev.Item == nil {
			return nil
		}
		if ev.Item.Type == "function_call_output" {
			var resp any
			if json.Unmarshal([]byte(ev.Item.Output), &resp) != nil {
				resp = map[string]any{"result": ev.Item.Output}
			}
			b, _ := json.Marshal(map[string]any{
				"toolResponse": map[string]any{
					"functionResponses": []map[string]any{{
						"id":       ev.Item.CallID,
						"response": resp,
					}},
				},
			})
			return [][]byte{b}
		}
		var parts []map[string]any
		for _, c := range ev.Item.Content {
			if c.Text != "" {
				parts = append(parts, map[string]any{"text": c.Text})
			}
		}
		if len(parts) == 0 {
			return nil
		}
		role := ev.Item.Role
		if role == "" {
			role = "user"
		}
		b, _ := json.Marshal(map[string]any{
			"clientContent": map[string]any{
				"turns": []map[string]any{{
					"role":  role,
					"parts": parts,
				}},
				"turnComplete": false,
			},
		})
		return [][]byte{b}
	case "response.create":
		b, _ := json.Marshal(map[string]any{
			"clientContent": map[string]any{
				"turnComplete": true,
			},
		})
		return [][]byte{b}
	}
	return nil
}

func (t *wsTranslator) geminiToOpenAIUpstream(frame []byte) [][]byte {
	var msg struct {
		SetupComplete *struct{} `json:"setupComplete,omitempty"`
		ServerContent *struct {
			TurnComplete bool `json:"turnComplete,omitempty"`
			ModelTurn    *struct {
				Parts []struct {
					Text       string `json:"text,omitempty"`
					InlineData *struct {
						MimeType string `json:"mimeType,omitempty"`
						Data     string `json:"data,omitempty"`
					} `json:"inlineData,omitempty"`
				} `json:"parts,omitempty"`
			} `json:"modelTurn,omitempty"`
		} `json:"serverContent,omitempty"`
		ToolCall *struct {
			FunctionCalls []struct {
				ID   string          `json:"id,omitempty"`
				Name string          `json:"name"`
				Args json.RawMessage `json:"args,omitempty"`
			} `json:"functionCalls,omitempty"`
		} `json:"toolCall,omitempty"`
		UsageMetadata *struct {
			PromptTokenCount     int `json:"promptTokenCount,omitempty"`
			CandidatesTokenCount int `json:"candidatesTokenCount,omitempty"`
		} `json:"usageMetadata,omitempty"`
	}
	if json.Unmarshal(frame, &msg) != nil {
		return nil
	}
	var out [][]byte
	if msg.SetupComplete != nil {
		out = append(out, []byte(`{"type":"session.updated"}`))
	}
	if msg.ServerContent != nil && msg.ServerContent.ModelTurn != nil {
		for _, p := range msg.ServerContent.ModelTurn.Parts {
			if p.Text != "" {
				b, _ := json.Marshal(map[string]any{
					"type":  "response.text.delta",
					"delta": p.Text,
				})
				out = append(out, b)
			}
			if p.InlineData != nil && p.InlineData.Data != "" {
				b, _ := json.Marshal(map[string]any{
					"type":  "response.audio.delta",
					"delta": p.InlineData.Data,
				})
				out = append(out, b)
			}
		}
	}
	if msg.ToolCall != nil {
		for _, fc := range msg.ToolCall.FunctionCalls {
			args := "{}"
			if len(fc.Args) > 0 {
				args = string(fc.Args)
			}
			b, _ := json.Marshal(map[string]any{
				"type": "response.output_item.done",
				"item": map[string]any{
					"type":      "function_call",
					"call_id":   fc.ID,
					"name":      fc.Name,
					"arguments": args,
				},
			})
			out = append(out, b)
		}
	}
	if msg.ServerContent != nil && msg.ServerContent.TurnComplete {
		resp := map[string]any{"status": "completed"}
		if msg.UsageMetadata != nil {
			resp["usage"] = map[string]any{
				"input_tokens":  msg.UsageMetadata.PromptTokenCount,
				"output_tokens": msg.UsageMetadata.CandidatesTokenCount,
			}
		}
		b, _ := json.Marshal(map[string]any{
			"type":     "response.done",
			"response": resp,
		})
		out = append(out, b)
	}
	return out
}

func (t *wsTranslator) geminiToOpenAIClient(frame []byte) [][]byte {
	var msg struct {
		Setup *struct {
			Model             string `json:"model,omitempty"`
			SystemInstruction *struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"systemInstruction,omitempty"`
		} `json:"setup,omitempty"`
		ClientContent *struct {
			TurnComplete bool `json:"turnComplete,omitempty"`
			Turns        []struct {
				Role  string `json:"role"`
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"turns,omitempty"`
		} `json:"clientContent,omitempty"`
		RealtimeInput *struct {
			MediaChunks []struct {
				Data string `json:"data"`
			} `json:"mediaChunks,omitempty"`
		} `json:"realtimeInput,omitempty"`
	}
	if json.Unmarshal(frame, &msg) != nil {
		return nil
	}
	var out [][]byte
	if msg.Setup != nil {
		sess := map[string]any{}
		if msg.Setup.SystemInstruction != nil {
			var sb strings.Builder
			for _, p := range msg.Setup.SystemInstruction.Parts {
				sb.WriteString(p.Text)
			}
			sess["instructions"] = sb.String()
		}
		b, _ := json.Marshal(map[string]any{"type": "session.update", "session": sess})
		out = append(out, b)
	}
	if msg.RealtimeInput != nil {
		for _, ch := range msg.RealtimeInput.MediaChunks {
			if ch.Data != "" {
				b, _ := json.Marshal(map[string]any{"type": "input_audio_buffer.append", "audio": ch.Data})
				out = append(out, b)
			}
		}
	}
	if msg.ClientContent != nil {
		for _, turn := range msg.ClientContent.Turns {
			var sb strings.Builder
			for _, p := range turn.Parts {
				sb.WriteString(p.Text)
			}
			if sb.Len() > 0 {
				role := turn.Role
				if role == "" {
					role = "user"
				}
				b, _ := json.Marshal(map[string]any{
					"type": "conversation.item.create",
					"item": map[string]any{
						"type":    "message",
						"role":    role,
						"content": []map[string]any{{"type": "input_text", "text": sb.String()}},
					},
				})
				out = append(out, b)
			}
		}
		if msg.ClientContent.TurnComplete {
			out = append(out, []byte(`{"type":"response.create"}`))
		}
	}
	return out
}

func (t *wsTranslator) openAIToGeminiUpstream(frame []byte) [][]byte {
	var ev struct {
		Type  string `json:"type"`
		Delta string `json:"delta,omitempty"`
	}
	if json.Unmarshal(frame, &ev) != nil {
		return nil
	}
	switch ev.Type {
	case "session.updated", "session.created":
		return [][]byte{[]byte(`{"setupComplete":{}}`)}
	case "response.text.delta":
		b, _ := json.Marshal(map[string]any{
			"serverContent": map[string]any{
				"modelTurn": map[string]any{
					"parts": []map[string]any{{"text": ev.Delta}},
				},
			},
		})
		return [][]byte{b}
	case "response.audio.delta":
		b, _ := json.Marshal(map[string]any{
			"serverContent": map[string]any{
				"modelTurn": map[string]any{
					"parts": []map[string]any{{"inlineData": map[string]any{"mimeType": "audio/pcm;rate=24000", "data": ev.Delta}}},
				},
			},
		})
		return [][]byte{b}
	case "response.done":
		return [][]byte{[]byte(`{"serverContent":{"turnComplete":true}}`)}
	}
	return nil
}

func sniffRealtimeUsage(proto string, frame []byte) *qw.Usage {
	if proto == qw.PGemini {
		var g struct {
			UsageMetadata *struct {
				PromptTokenCount     int `json:"promptTokenCount"`
				CandidatesTokenCount int `json:"candidatesTokenCount"`
			} `json:"usageMetadata"`
		}
		if json.Unmarshal(frame, &g) == nil && g.UsageMetadata != nil {
			return &qw.Usage{
				Prompt:     g.UsageMetadata.PromptTokenCount,
				Completion: g.UsageMetadata.CandidatesTokenCount,
				Protocol:   qw.PGemini,
				Counted:    true,
			}
		}
		return nil
	}
	var ev struct {
		Type     string `json:"type"`
		Response *struct {
			Usage *struct {
				InputTokens        int `json:"input_tokens"`
				OutputTokens       int `json:"output_tokens"`
				InputTokenDetails  *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"input_tokens_details"`
			} `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(frame, &ev) == nil && ev.Type == "response.done" && ev.Response != nil && ev.Response.Usage != nil {
		u := &qw.Usage{
			Prompt:     ev.Response.Usage.InputTokens,
			Completion: ev.Response.Usage.OutputTokens,
			Protocol:   qw.PResponses,
			Counted:    true,
		}
		if ev.Response.Usage.InputTokenDetails != nil {
			u.CachedRead = ev.Response.Usage.InputTokenDetails.CachedTokens
		}
		return u
	}
	return nil
}
