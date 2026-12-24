package quadwire

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMediaMultimodalAllProtocols(t *testing.T) {
	// PDF document across all 4 protocols
	pdfReq := &Request{
		Model: "m",
		Messages: []Message{{
			Role: "user",
			Parts: []Part{
				{Kind: KText, Text: "summarize pdf"},
				{Kind: KMedia, Media: &MediaPart{
					MediaType: "document",
					MimeType:  "application/pdf",
					Data:      "JVBERi0xLjQK",
					Filename:  "spec.pdf",
				}},
			},
		}},
	}
	for _, p := range protos() {
		w, err := Build(p, pdfReq)
		if err != nil || !json.Valid(w) {
			t.Fatalf("build pdf %s: err=%v wire=%s", p, err, w)
		}
		parsed, err := Parse(p, w)
		if err != nil {
			t.Fatalf("parse pdf %s: %v", p, err)
		}
		med := meshFind(parsed, KMedia)
		if med == nil || med.Media == nil || med.Media.MediaType != "document" || med.Media.Data != "JVBERi0xLjQK" {
			t.Fatalf("%s pdf media lost: %+v", p, med)
		}
	}

	// Audio & video across Chat, Responses, and Gemini; Anthropic rejects audio/video explicitly
	fps := 2
	avReq := &Request{
		Model: "qwen3-omni",
		Messages: []Message{{
			Role: "user",
			Parts: []Part{
				{Kind: KMedia, Media: &MediaPart{MediaType: "audio", MimeType: "audio/wav", Data: "UklGRg=="}},
				{Kind: KMedia, Media: &MediaPart{MediaType: "video", MimeType: "video/mp4", URL: "https://example.com/v.mp4", FPS: &fps}},
			},
		}},
	}
	for _, p := range []string{PChat, PResponses, PGemini} {
		w, err := Build(p, avReq)
		if err != nil || !json.Valid(w) {
			t.Fatalf("build av %s: err=%v wire=%s", p, err, w)
		}
		parsed, err := Parse(p, w)
		if err != nil {
			t.Fatalf("parse av %s: %v", p, err)
		}
		var sawAudio, sawVideo bool
		for _, part := range parsed.Messages[0].Parts {
			if part.Kind == KMedia && part.Media != nil {
				if part.Media.MediaType == "audio" && part.Media.Data == "UklGRg==" {
					sawAudio = true
				}
				if part.Media.MediaType == "video" && part.Media.URL == "https://example.com/v.mp4" {
					sawVideo = true
				}
			}
		}
		if !sawAudio || !sawVideo {
			t.Fatalf("%s av media incomplete: audio=%v video=%v wire=%s", p, sawAudio, sawVideo, w)
		}
	}
	if _, err := Build(PAnthropic, avReq); err == nil {
		t.Fatal("expected Anthropic build to explicitly reject audio/video media")
	}
}

func TestBuiltinToolsAndServerBlocks(t *testing.T) {
	// Same-vendor Anthropic built-in tool replay preserves exact version/parameters
	anthIn := []byte(`{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"tools":[
			{"type":"bash_20250124","name":"bash"},
			{"type":"web_search_20250305","name":"web_search","max_uses":5}
		],
		"messages":[{"role":"user","content":"check status"}]
	}`)
	req, err := Parse(PAnthropic, anthIn)
	if err != nil {
		t.Fatal(err)
	}
	anthOut, err := Build(PAnthropic, req)
	if err != nil || !strings.Contains(string(anthOut), `"bash_20250124"`) || !strings.Contains(string(anthOut), `"max_uses":5`) {
		t.Fatalf("anthropic same-vendor builtin tool lost: err=%v out=%s", err, anthOut)
	}
	gemOut, err := Build(PGemini, req)
	if err != nil || !strings.Contains(string(gemOut), `"googleSearch":{}`) {
		t.Fatalf("gemini web_search translation lost: err=%v out=%s", err, gemOut)
	}
	respOut, err := Build(PResponses, req)
	if err != nil || !strings.Contains(string(respOut), `"web_search_preview"`) {
		t.Fatalf("responses web_search translation lost: err=%v out=%s", err, respOut)
	}

	// Whole server block round-trip on Anthropic
	anthWhole := []byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"server_tool_use","id":"srv_1","name":"web_search","input":{"query":"go"}},{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":3}}`)
	decoded, err := DecodeWhole(PAnthropic, anthWhole)
	if err != nil || len(decoded.ServerBlocks) != 1 {
		t.Fatalf("anthropic whole server_tool_use failed: %+v err=%v", decoded, err)
	}
	reencoded, err := EncodeWhole(PAnthropic, decoded)
	if err != nil || !strings.Contains(string(reencoded), `"server_tool_use"`) {
		t.Fatalf("anthropic whole server_tool_use re-encode failed: err=%v body=%s", err, reencoded)
	}
}

func TestEmbeddingsTranslationAndGateway(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, ":batchEmbedContents") {
			t.Fatalf("expected gemini :batchEmbedContents, got %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"embeddings":[{"values":[0.1,0.2]},{"values":[0.3,0.4]}]}`))
	}))
	defer up.Close()

	sink := &sliceSink{}
	g := NewGateway(Options{BaseURL: up.URL, UpstreamProto: PGemini, FactSink: sink})
	defer g.Close()

	req, _ := http.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"text-embedding-004","input":["hello","world"],"dimensions":2}`))
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("embed gateway failed: %d %s", rec.Code, rec.Body.String())
	}
	er, err := DecodeEmbedResp(PChat, rec.Body.Bytes())
	if err != nil || len(er.Data) != 2 || string(er.Data[1].Embedding) != `[0.3,0.4]` {
		t.Fatalf("unexpected embed response: %+v err=%v raw=%s", er, err, rec.Body.String())
	}
}

func TestNonChatStreamingMultipartPassthrough(t *testing.T) {
	var gotAuth, gotCT, gotField, gotFile, gotMethod, gotModelsQuery string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotMethod = r.Method
		switch r.URL.Path {
		case "/v1/models":
			gotModelsQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
		case "/v1/audio/transcriptions":
			gotCT = r.Header.Get("Content-Type")
			mr, err := r.MultipartReader()
			if err != nil {
				t.Errorf("MultipartReader failed: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Errorf("NextPart: %v", err)
					return
				}
				b, _ := io.ReadAll(p)
				switch p.FormName() {
				case "model":
					gotField = string(b)
				case "file":
					gotFile = string(b)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"transcribed"}`))
		}
	}))
	defer up.Close()

	sink := &sliceSink{}
	g := NewGateway(Options{BaseURL: up.URL, UpstreamAPIKey: "real-k", FactSink: sink})
	defer g.Close()

	// 1. GET /v1/models
	r1, _ := http.NewRequest(http.MethodGet, "/v1/models?limit=10", nil)
	r1.Header.Set("Authorization", "Bearer caller-secret")
	rec1 := httptest.NewRecorder()
	g.ServeHTTP(rec1, r1)
	if rec1.Code != http.StatusOK || gotMethod != http.MethodGet || gotModelsQuery != "limit=10" || gotAuth != "Bearer real-k" {
		t.Fatalf("GET /v1/models passthrough wrong: code=%d method=%s q=%s auth=%s", rec1.Code, gotMethod, gotModelsQuery, gotAuth)
	}

	// 2. Streaming multipart upload /v1/audio/transcriptions
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("model", "whisper-1")
	fw, _ := mw.CreateFormFile("file", "clip.wav")
	_, _ = fw.Write([]byte("RIFF-WAV-BYTES"))
	_ = mw.Close()

	r2, _ := http.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &mpBuf)
	r2.Header.Set("Content-Type", mw.FormDataContentType())
	rec2 := httptest.NewRecorder()
	g.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusOK || !strings.Contains(gotCT, "multipart/form-data") || gotField != "whisper-1" || gotFile != "RIFF-WAV-BYTES" {
		t.Fatalf("multipart passthrough wrong: code=%d ct=%s field=%q file=%q", rec2.Code, gotCT, gotField, gotFile)
	}
}
