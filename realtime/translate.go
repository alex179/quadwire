package realtime

import (
	"encoding/json"
	"strings"

	qw "github.com/alex179/quadwire"
)

type wsTranslator struct{ cProto, uProto, model string }

func newTranslator(cProto, uProto, model string) *wsTranslator {
	return &wsTranslator{cProto: cProto, uProto: uProto, model: model}
}

func marshalFrame(v any) [][]byte {
	b, _ := json.Marshal(v)
	return [][]byte{b}
}

func (t *wsTranslator) ClientToUpstream(frame []byte) [][]byte {
	if t.cProto != qw.PGemini && t.uProto == qw.PGemini {
		return t.openAIToGeminiClient(frame)
	}
	if t.cProto == qw.PGemini && t.uProto != qw.PGemini {
		return t.geminiToOpenAIClient(frame)
	}
	return [][]byte{frame}
}

func (t *wsTranslator) UpstreamToClient(frame []byte) [][]byte {
	if t.cProto != qw.PGemini && t.uProto == qw.PGemini {
		return t.geminiToOpenAIUpstream(frame)
	}
	if t.cProto == qw.PGemini && t.uProto != qw.PGemini {
		return t.openAIToGeminiUpstream(frame)
	}
	return [][]byte{frame}
}

type rtPart struct {
	Text       string `json:"text,omitempty"`
	InlineData *struct {
		MimeType string `json:"mimeType,omitempty"`
		Data     string `json:"data,omitempty"`
	} `json:"inlineData,omitempty"`
}

type rtOAIEvent struct {
	Type    string `json:"type"`
	Audio   string `json:"audio,omitempty"`
	Delta   string `json:"delta,omitempty"`
	Session *struct {
		Model        string   `json:"model,omitempty"`
		Instructions string   `json:"instructions,omitempty"`
		Modalities   []string `json:"modalities,omitempty"`
		Voice        string   `json:"voice,omitempty"`
		Tools        []struct {
			Type        string          `json:"type,omitempty"`
			Name        string          `json:"name,omitempty"`
			Description string          `json:"description,omitempty"`
			Parameters  json.RawMessage `json:"parameters,omitempty"`
		} `json:"tools,omitempty"`
	} `json:"session,omitempty"`
	Item *struct {
		Type      string `json:"type,omitempty"`
		Role      string `json:"role,omitempty"`
		CallID    string `json:"call_id,omitempty"`
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
		Output    string `json:"output,omitempty"`
		Content   []struct {
			Type     string `json:"type"`
			Text     string `json:"text,omitempty"`
			ImageURL string `json:"image_url,omitempty"`
		} `json:"content,omitempty"`
	} `json:"item,omitempty"`
	Response *struct {
		Usage *struct {
			InputTokens       int `json:"input_tokens"`
			OutputTokens      int `json:"output_tokens"`
			InputTokenDetails *struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	} `json:"response,omitempty"`
}

type rtGeminiMsg struct {
	Setup *struct {
		SystemInstruction *struct {
			Parts []rtPart `json:"parts"`
		} `json:"systemInstruction,omitempty"`
		Tools []struct {
			FunctionDeclarations []struct {
				Name        string          `json:"name"`
				Description string          `json:"description,omitempty"`
				Parameters  json.RawMessage `json:"parameters,omitempty"`
			} `json:"functionDeclarations,omitempty"`
		} `json:"tools,omitempty"`
		GenerationConfig *struct {
			ResponseModalities []string `json:"responseModalities,omitempty"`
			SpeechConfig       *struct {
				VoiceConfig *struct {
					PrebuiltVoiceConfig *struct {
						VoiceName string `json:"voiceName,omitempty"`
					} `json:"prebuiltVoiceConfig,omitempty"`
				} `json:"voiceConfig,omitempty"`
			} `json:"speechConfig,omitempty"`
		} `json:"generationConfig,omitempty"`
	} `json:"setup,omitempty"`
	SetupComplete *struct{} `json:"setupComplete,omitempty"`
	ClientContent *struct {
		TurnComplete bool `json:"turnComplete,omitempty"`
		Turns        []struct {
			Role  string   `json:"role"`
			Parts []rtPart `json:"parts"`
		} `json:"turns,omitempty"`
	} `json:"clientContent,omitempty"`
	ServerContent *struct {
		TurnComplete bool `json:"turnComplete,omitempty"`
		Interrupted  bool `json:"interrupted,omitempty"`
		ModelTurn    *struct {
			Parts []rtPart `json:"parts,omitempty"`
		} `json:"modelTurn,omitempty"`
	} `json:"serverContent,omitempty"`
	RealtimeInput *struct {
		MediaChunks []struct {
			MimeType string `json:"mimeType,omitempty"`
			Data     string `json:"data"`
		} `json:"mediaChunks,omitempty"`
	} `json:"realtimeInput,omitempty"`
	ToolCall *struct {
		FunctionCalls []struct {
			ID   string          `json:"id,omitempty"`
			Name string          `json:"name"`
			Args json.RawMessage `json:"args,omitempty"`
		} `json:"functionCalls,omitempty"`
	} `json:"toolCall,omitempty"`
	ToolResponse *struct {
		FunctionResponses []struct {
			ID       string          `json:"id,omitempty"`
			Response json.RawMessage `json:"response,omitempty"`
		} `json:"functionResponses,omitempty"`
	} `json:"toolResponse,omitempty"`
	UsageMetadata *struct {
		PromptTokenCount     int `json:"promptTokenCount,omitempty"`
		CandidatesTokenCount int `json:"candidatesTokenCount,omitempty"`
	} `json:"usageMetadata,omitempty"`
}

func (t *wsTranslator) openAIToGeminiClient(frame []byte) [][]byte {
	var ev rtOAIEvent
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
		if ev.Session != nil {
			if ev.Session.Instructions != "" {
				setup["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": ev.Session.Instructions}}}
			}
			var decls []map[string]any
			for _, tool := range ev.Session.Tools {
				if tool.Name == "" || (tool.Type != "" && tool.Type != "function") {
					continue
				}
				d := map[string]any{"name": tool.Name}
				if tool.Description != "" {
					d["description"] = tool.Description
				}
				if len(tool.Parameters) > 0 {
					d["parameters"] = tool.Parameters
				}
				decls = append(decls, d)
			}
			if len(decls) > 0 {
				setup["tools"] = []map[string]any{{"functionDeclarations": decls}}
			}
			genCfg := map[string]any{}
			if len(ev.Session.Modalities) > 0 {
				mods := make([]string, 0, len(ev.Session.Modalities))
				for _, mod := range ev.Session.Modalities {
					if u := strings.ToUpper(strings.TrimSpace(mod)); u != "" {
						mods = append(mods, u)
					}
				}
				if len(mods) > 0 {
					genCfg["responseModalities"] = mods
				}
			}
			if ev.Session.Voice != "" {
				genCfg["speechConfig"] = map[string]any{"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": ev.Session.Voice}}}
			}
			if len(genCfg) > 0 {
				setup["generationConfig"] = genCfg
			}
		}
		return marshalFrame(map[string]any{"setup": setup})
	case "input_audio_buffer.append":
		if ev.Audio == "" {
			return nil
		}
		return marshalFrame(map[string]any{
			"realtimeInput": map[string]any{
				"mediaChunks": []map[string]any{{"mimeType": "audio/pcm;rate=16000", "data": ResamplePCM16Base64(ev.Audio, 24000, 16000)}},
			},
		})
	case "input_audio_buffer.commit", "response.create":
		return [][]byte{[]byte(`{"clientContent":{"turnComplete":true}}`)}
	case "input_audio_buffer.clear", "conversation.item.truncate", "response.cancel":
		return [][]byte{[]byte(`{"realtimeInput":{"activityEnd":{}}}`)}
	case "conversation.item.create":
		if ev.Item == nil {
			return nil
		}
		if ev.Item.Type == "function_call_output" {
			var resp any
			if json.Unmarshal([]byte(ev.Item.Output), &resp) != nil {
				resp = map[string]any{"result": ev.Item.Output}
			}
			return marshalFrame(map[string]any{
				"toolResponse": map[string]any{"functionResponses": []map[string]any{{"id": ev.Item.CallID, "response": resp}}},
			})
		}
		var parts, mediaChunks []map[string]any
		for _, c := range ev.Item.Content {
			if c.Text != "" {
				parts = append(parts, map[string]any{"text": c.Text})
			}
			if c.Type == "input_image" && c.ImageURL != "" {
				mime, data := "image/jpeg", c.ImageURL
				if strings.HasPrefix(data, "data:") {
					if comma := strings.IndexByte(data, ','); comma > 5 {
						if meta := strings.TrimSuffix(data[5:comma], ";base64"); meta != "" {
							mime = meta
						}
						data = data[comma+1:]
					}
				}
				mediaChunks = append(mediaChunks, map[string]any{"mimeType": mime, "data": data})
			}
		}
		var out [][]byte
		if len(mediaChunks) > 0 {
			out = append(out, marshalFrame(map[string]any{"realtimeInput": map[string]any{"mediaChunks": mediaChunks}})...)
		}
		if len(parts) > 0 {
			role := ev.Item.Role
			if role == "" {
				role = "user"
			}
			out = append(out, marshalFrame(map[string]any{
				"clientContent": map[string]any{"turns": []map[string]any{{"role": role, "parts": parts}}, "turnComplete": false},
			})...)
		}
		return out
	}
	return nil
}

func (t *wsTranslator) geminiToOpenAIUpstream(frame []byte) [][]byte {
	var msg rtGeminiMsg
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
				out = append(out, marshalFrame(map[string]any{"type": "response.text.delta", "delta": p.Text})...)
			}
			if p.InlineData != nil && p.InlineData.Data != "" {
				out = append(out, marshalFrame(map[string]any{"type": "response.audio.delta", "delta": p.InlineData.Data})...)
			}
		}
	}
	if msg.ToolCall != nil {
		for _, fc := range msg.ToolCall.FunctionCalls {
			args := "{}"
			if len(fc.Args) > 0 {
				args = string(fc.Args)
			}
			out = append(out, marshalFrame(map[string]any{
				"type": "response.output_item.done",
				"item": map[string]any{"type": "function_call", "call_id": fc.ID, "name": fc.Name, "arguments": args},
			})...)
		}
	}
	if msg.ServerContent != nil && msg.ServerContent.Interrupted {
		out = append(out, []byte(`{"type":"input_audio_buffer.speech_started"}`), []byte(`{"type":"response.cancelled"}`))
	}
	if msg.ServerContent != nil && msg.ServerContent.TurnComplete {
		resp := map[string]any{"status": "completed"}
		if msg.UsageMetadata != nil {
			resp["usage"] = map[string]any{"input_tokens": msg.UsageMetadata.PromptTokenCount, "output_tokens": msg.UsageMetadata.CandidatesTokenCount}
		}
		out = append(out, marshalFrame(map[string]any{"type": "response.done", "response": resp})...)
	}
	return out
}

func (t *wsTranslator) geminiToOpenAIClient(frame []byte) [][]byte {
	var msg rtGeminiMsg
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
		var tools []map[string]any
		for _, tg := range msg.Setup.Tools {
			for _, fn := range tg.FunctionDeclarations {
				entry := map[string]any{"type": "function", "name": fn.Name}
				if fn.Description != "" {
					entry["description"] = fn.Description
				}
				if len(fn.Parameters) > 0 {
					entry["parameters"] = fn.Parameters
				}
				tools = append(tools, entry)
			}
		}
		if len(tools) > 0 {
			sess["tools"] = tools
		}
		if gc := msg.Setup.GenerationConfig; gc != nil {
			if len(gc.ResponseModalities) > 0 {
				mods := make([]string, 0, len(gc.ResponseModalities))
				for _, m := range gc.ResponseModalities {
					if low := strings.ToLower(strings.TrimSpace(m)); low != "" {
						mods = append(mods, low)
					}
				}
				if len(mods) > 0 {
					sess["modalities"] = mods
				}
			}
			if gc.SpeechConfig != nil && gc.SpeechConfig.VoiceConfig != nil && gc.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig != nil && gc.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName != "" {
				sess["voice"] = gc.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName
			}
		}
		out = append(out, marshalFrame(map[string]any{"type": "session.update", "session": sess})...)
	}
	if msg.RealtimeInput != nil {
		for _, ch := range msg.RealtimeInput.MediaChunks {
			if ch.Data != "" {
				audioData := ch.Data
				if strings.Contains(ch.MimeType, "16000") {
					audioData = ResamplePCM16Base64(audioData, 16000, 24000)
				}
				out = append(out, marshalFrame(map[string]any{"type": "input_audio_buffer.append", "audio": audioData})...)
			}
		}
	}
	if msg.ToolResponse != nil {
		for _, fr := range msg.ToolResponse.FunctionResponses {
			out = append(out, marshalFrame(map[string]any{
				"type": "conversation.item.create",
				"item": map[string]any{"type": "function_call_output", "call_id": fr.ID, "output": string(fr.Response)},
			})...)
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
				out = append(out, marshalFrame(map[string]any{
					"type": "conversation.item.create",
					"item": map[string]any{"type": "message", "role": role, "content": []map[string]any{{"type": "input_text", "text": sb.String()}}},
				})...)
			}
		}
		if msg.ClientContent.TurnComplete {
			out = append(out, []byte(`{"type":"response.create"}`))
		}
	}
	return out
}

func (t *wsTranslator) openAIToGeminiUpstream(frame []byte) [][]byte {
	var ev rtOAIEvent
	if json.Unmarshal(frame, &ev) != nil {
		return nil
	}
	switch ev.Type {
	case "session.updated", "session.created":
		return [][]byte{[]byte(`{"setupComplete":{}}`)}
	case "response.text.delta":
		return marshalFrame(map[string]any{"serverContent": map[string]any{"modelTurn": map[string]any{"parts": []map[string]any{{"text": ev.Delta}}}}})
	case "response.audio.delta":
		return marshalFrame(map[string]any{"serverContent": map[string]any{"modelTurn": map[string]any{"parts": []map[string]any{{"inlineData": map[string]any{"mimeType": "audio/pcm;rate=24000", "data": ev.Delta}}}}}})
	case "response.output_item.done":
		if ev.Item != nil && ev.Item.Type == "function_call" {
			var args any = map[string]any{}
			if ev.Item.Arguments != "" {
				var parsed any
				if json.Unmarshal([]byte(ev.Item.Arguments), &parsed) == nil {
					args = parsed
				}
			}
			return marshalFrame(map[string]any{"toolCall": map[string]any{"functionCalls": []map[string]any{{"id": ev.Item.CallID, "name": ev.Item.Name, "args": args}}}})
		}
	case "response.cancelled":
		return [][]byte{[]byte(`{"serverContent":{"interrupted":true}}`)}
	case "response.done":
		return [][]byte{[]byte(`{"serverContent":{"turnComplete":true}}`)}
	}
	return nil
}

func sniffRealtimeUsage(proto string, frame []byte) *qw.Usage {
	if proto == qw.PGemini {
		var g rtGeminiMsg
		if json.Unmarshal(frame, &g) == nil && g.UsageMetadata != nil {
			return &qw.Usage{Prompt: g.UsageMetadata.PromptTokenCount, Completion: g.UsageMetadata.CandidatesTokenCount, Protocol: qw.PGemini, Counted: true}
		}
		return nil
	}
	var ev rtOAIEvent
	if json.Unmarshal(frame, &ev) == nil && ev.Type == "response.done" && ev.Response != nil && ev.Response.Usage != nil {
		u := &qw.Usage{Prompt: ev.Response.Usage.InputTokens, Completion: ev.Response.Usage.OutputTokens, Protocol: qw.PResponses, Counted: true}
		if ev.Response.Usage.InputTokenDetails != nil {
			u.CachedRead = ev.Response.Usage.InputTokenDetails.CachedTokens
		}
		return u
	}
	return nil
}
