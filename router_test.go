package quadwire

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type routerDiscardSink struct{}

func (routerDiscardSink) Record(Record) {}

func TestRouterGlobModelMapAndRewriteJSONModel(t *testing.T) {
	orig := []byte(`{"messages":[{"role":"user","content":"say {\"model\":\"do-not-touch\"}"}],"model":"alias-fast","stream":false}`)
	rewritten := rewriteJSONModel(orig, "upstream-model-v2")
	var parsed map[string]any
	if err := json.Unmarshal(rewritten, &parsed); err != nil {
		t.Fatalf("invalid rewritten json: %v (%s)", err, rewritten)
	}
	if parsed["model"] != "upstream-model-v2" {
		t.Fatalf("top-level model=%v, want upstream-model-v2", parsed["model"])
	}
	msgs := parsed["messages"].([]any)
	msg0 := msgs[0].(map[string]any)
	if !strings.Contains(msg0["content"].(string), `"model":"do-not-touch"`) {
		t.Fatalf("nested content corrupted: %v", msg0["content"])
	}

	var gotModels []string
	upFast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotModels = append(gotModels, peekModel(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
	defer upFast.Close()

	upSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotModels = append(gotModels, "slow:"+peekModel(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok2"},"finish_reason":"stop"}]}`))
	}))
	defer upSlow.Close()

	g := NewGateway(Options{
		FactSink: routerDiscardSink{},
		Candidates: []Candidate{
			{
				Name:     "fast-pool",
				BaseURL:  upFast.URL,
				Proto:    PChat,
				Models:   []string{"claude-*", "alias-*"},
				ModelMap: map[string]string{"alias-fast": "deepseek-chat"},
				Priority: 1,
			},
			{
				Name:     "slow-pool",
				BaseURL:  upSlow.URL,
				Proto:    PChat,
				Models:   []string{"*pro"},
				Priority: 2,
			},
		},
	})
	defer g.Close()

	// 1. Passthrough matches fast-pool + rewrites model alias
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(orig))
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("passthrough status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Anthropic -> Chat translation routes claude-* to fast-pool
	anthBody := []byte(`{"model":"claude-sonnet-4","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	req2 := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(anthBody))
	rec2 := httptest.NewRecorder()
	g.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("translate status=%d body=%s", rec2.Code, rec2.Body.String())
	}

	// 3. Unmatched model returns 503
	req3 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"unknown-model","messages":[{"role":"user","content":"hi"}]}`)))
	rec3 := httptest.NewRecorder()
	g.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusServiceUnavailable {
		t.Fatalf("unmatched model status=%d, want 503", rec3.Code)
	}

	if len(gotModels) != 2 || gotModels[0] != "deepseek-chat" || gotModels[1] != "claude-sonnet-4" {
		t.Fatalf("unexpected upstream models: %+v", gotModels)
	}
	st := g.Stats()
	if st.RequestsTotal != 3 || st.PassthroughTotal != 1 || st.TranslateTotal != 1 || st.PromptTokens != 20 {
		t.Fatalf("unexpected stats: %+v", st)
	}
}

func TestRouterPriorityWeightAndFailoverStats(t *testing.T) {
	var hitsA, hitsB atomic.Int64
	upA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer upA.Close()

	upB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3}}`))
	}))
	defer upB.Close()

	g := NewGateway(Options{
		FactSink: routerDiscardSink{},
		Candidates: []Candidate{
			{Name: "primary", BaseURL: upA.URL, Proto: PChat, Priority: 1},
			{Name: "backup", BaseURL: upB.URL, Proto: PChat, Priority: 2},
		},
	})
	defer g.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)))
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "recovered") {
		t.Fatalf("failover failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := g.Stats()
	if st.FailoversTotal != 1 || st.Errors429 != 1 || st.PromptTokens != 7 || st.CompletionTokens != 3 {
		t.Fatalf("unexpected failover stats: %+v", st)
	}

	// Weighted round-robin verification on same priority tier
	r := newCandidateRouter([]Candidate{
		{Name: "heavy", BaseURL: "https://a.example.com", Weight: 3, Priority: 1},
		{Name: "light", BaseURL: "https://b.example.com", Weight: 1, Priority: 1},
	})
	counts := map[string]int{}
	for range 12 {
		cands := r.selectFor("gpt-4o", nil)
		counts[cands[0].Name]++
	}
	if counts["heavy"] != 9 || counts["light"] != 3 {
		t.Fatalf("weighted distribution wrong: %+v", counts)
	}
}

func TestAzureOpenAIRoutingAndEmbeddings(t *testing.T) {
	if got := InferDialect("https://my-resource.openai.azure.com", "gpt-4o"); got != DialectAzure {
		t.Fatalf("InferDialect azure = %q", got)
	}

	var gotURLs []string
	var gotAPIKeys []string
	var gotAuths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURLs = append(gotURLs, r.URL.RequestURI())
		gotAPIKeys = append(gotAPIKeys, r.Header.Get("api-key"))
		gotAuths = append(gotAuths, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/embeddings") {
			_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"text-embed","usage":{"prompt_tokens":4,"total_tokens":4}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"az1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"azure-ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	g := NewGateway(Options{
		FactSink: routerDiscardSink{},
		Candidates: []Candidate{{
			Name:       "azure-east",
			BaseURL:    srv.URL,
			Proto:      PChat,
			Dialect:    DialectAzure,
			APIKey:     "az-secret",
			APIVersion: "2024-12-01-preview",
		}},
	})
	defer g.Close()

	rec1 := httptest.NewRecorder()
	g.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"gpt-4o-dep","messages":[{"role":"user","content":"hi"}]}`))))
	if rec1.Code != http.StatusOK {
		t.Fatalf("azure chat failed: %d %s", rec1.Code, rec1.Body.String())
	}

	rec2 := httptest.NewRecorder()
	g.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(`{"model":"emb-dep","input":"hello"}`))))
	if rec2.Code != http.StatusOK {
		t.Fatalf("azure embed failed: %d %s", rec2.Code, rec2.Body.String())
	}

	if len(gotURLs) != 2 ||
		gotURLs[0] != "/openai/deployments/gpt-4o-dep/chat/completions?api-version=2024-12-01-preview" ||
		gotURLs[1] != "/openai/deployments/emb-dep/embeddings?api-version=2024-12-01-preview" {
		t.Fatalf("azure URLs wrong: %+v", gotURLs)
	}
	if gotAPIKeys[0] != "az-secret" || gotAPIKeys[1] != "az-secret" || gotAuths[0] != "" || gotAuths[1] != "" {
		t.Fatalf("azure auth wrong: apiKeys=%+v auths=%+v", gotAPIKeys, gotAuths)
	}
}

func TestTPMWindowAndFailover(t *testing.T) {
	w := newTPM(100)
	t0 := time.Now()
	if ok, _ := w.allow(t0, 60); !ok {
		t.Fatal("expected initial allow")
	}
	w.add(t0, 80)
	if ok, wait := w.allow(t0.Add(10*time.Second), 50); ok || wait <= 0 {
		t.Fatalf("expected TPM refuse, ok=%v wait=%v", ok, wait)
	}
	if ok, _ := w.allow(t0.Add(62*time.Second), 50); !ok {
		t.Fatal("expected TPM recovery after window expiry")
	}

	// Gateway TPM saturation triggers failover to secondary candidate
	up1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"from-p1"},"finish_reason":"stop"}],"usage":{"prompt_tokens":90,"completion_tokens":15}}`))
	}))
	defer up1.Close()
	up2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"from-p2"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
	defer up2.Close()

	g := NewGateway(Options{
		FactSink:   routerDiscardSink{},
		TPMWindows: map[string]int{"p1": 100},
		Candidates: []Candidate{
			{Name: "p1", BaseURL: up1.URL, Proto: PChat, Priority: 1},
			{Name: "p2", BaseURL: up2.URL, Proto: PChat, Priority: 2},
		},
	})
	defer g.Close()

	r1 := httptest.NewRecorder()
	g.ServeHTTP(r1, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"first"}]}`))))
	if r1.Code != http.StatusOK || !strings.Contains(r1.Body.String(), "from-p1") {
		t.Fatalf("first request failed: %d %s", r1.Code, r1.Body.String())
	}

	r2 := httptest.NewRecorder()
	g.ServeHTTP(r2, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"second"}]}`))))
	if r2.Code != http.StatusOK || !strings.Contains(r2.Body.String(), "from-p2") {
		t.Fatalf("expected failover to p2 on TPM exhaust, got %d %s", r2.Code, r2.Body.String())
	}
}

func TestV04ProtocolFieldsAndEmbeddings(t *testing.T) {
	// 1. Chat logprobs, n, modalities, audio, metadata
	inChat := []byte(`{"model":"gpt-4o-audio","messages":[{"role":"user","content":"hi"}],"logprobs":true,"top_logprobs":3,"n":2,"modalities":["text","audio"],"audio":{"voice":"alloy","format":"pcm16"},"metadata":{"env":"prod"}}`)
	req, err := Parse(PChat, inChat)
	if err != nil {
		t.Fatal(err)
	}
	if req.Logprobs == nil || !*req.Logprobs || req.TopLogprobs == nil || *req.TopLogprobs != 3 || req.N == nil || *req.N != 2 || len(req.Modalities) != 2 || req.AudioOutput == nil || req.AudioOutput.Voice != "alloy" {
		t.Fatalf("chat v0.4 fields missing in IR: %+v", req)
	}
	rebuilt, err := Build(PChat, req)
	if err != nil {
		t.Fatal(err)
	}
	sRebuilt := string(rebuilt)
	for _, want := range []string{`"logprobs":true`, `"top_logprobs":3`, `"n":2`, `"modalities":["text","audio"]`, `"voice":"alloy"`, `"format":"pcm16"`, `"metadata":{"env":"prod"}`} {
		if !strings.Contains(sRebuilt, want) {
			t.Fatalf("rebuilt chat missing %s: %s", want, sRebuilt)
		}
	}

	// 2. Gemini executableCode & codeExecutionResult whole + stream
	gemWhole := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"executableCode":{"language":"PYTHON","code":"print(1)"}},{"codeExecutionResult":{"outcome":"OUTCOME_OK","output":"1\n"}},{"text":"done"}]},"finishReason":"STOP"}]}`)
	resp, err := DecodeWhole(PGemini, gemWhole)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ServerBlocks) != 2 || resp.ServerBlocks[0].ServerType != "executable_code" || resp.ServerBlocks[1].ServerType != "code_execution_result" {
		t.Fatalf("gemini executableCode whole decode wrong: %+v", resp.ServerBlocks)
	}
	encGem, err := EncodeWhole(PGemini, resp)
	if err != nil || !strings.Contains(string(encGem), `"executableCode"`) || !strings.Contains(string(encGem), `"codeExecutionResult"`) {
		t.Fatalf("gemini executableCode encode wrong: err=%v body=%s", err, encGem)
	}

	// 3. Anthropic citations + auto betas
	anthWhole := []byte(`{"content":[{"type":"text","text":"cited answer","citations":[{"type":"web_search_result_location","url":"https://example.com"}]}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":3}}`)
	aResp, err := DecodeWhole(PAnthropic, anthWhole)
	if err != nil {
		t.Fatal(err)
	}
	if len(aResp.ServerBlocks) != 1 || aResp.ServerBlocks[0].ServerType != "citations" {
		t.Fatalf("anthropic citations missing: %+v", aResp.ServerBlocks)
	}

	var gotBeta string
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBeta = r.Header.Get("anthropic-beta")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"m1","type":"message","role":"assistant","content":[{"type":"text","text":"pdf ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`))
	}))
	defer anthSrv.Close()
	ag := NewGateway(Options{BaseURL: anthSrv.URL, UpstreamProto: PAnthropic, UpstreamAPIKey: "k", FactSink: routerDiscardSink{}})
	defer ag.Close()

	pdfChatReq := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":[{"type":"file","file":{"file_data":"data:application/pdf;base64,JVBERi0="}}]}]}`)
	recA := httptest.NewRecorder()
	ag.ServeHTTP(recA, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(pdfChatReq)))
	if recA.Code != http.StatusOK || !strings.Contains(gotBeta, "pdfs-2024-09-25") {
		t.Fatalf("expected pdfs-2024-09-25 in anthropic-beta, got status=%d beta=%q", recA.Code, gotBeta)
	}

	// 4. Gemini TaskType/Title + OpenAI InputTokens
	erGem, err := ParseEmbed(PGemini, []byte(`{"model":"models/text-embedding-004","taskType":"RETRIEVAL_QUERY","title":"MyDoc","content":{"parts":[{"text":"query text"}]}}`))
	if err != nil || erGem.TaskType != "RETRIEVAL_QUERY" || erGem.Title != "MyDoc" {
		t.Fatalf("gemini embed metadata lost: %+v err=%v", erGem, err)
	}
	erTok, err := ParseEmbed(PChat, []byte(`{"model":"text-embedding-3-small","input":[101,102,103]}`))
	if err != nil || len(erTok.InputTokens) != 1 || len(erTok.InputTokens[0]) != 3 {
		t.Fatalf("openai token embed parse failed: %+v err=%v", erTok, err)
	}
	builtTok, err := BuildEmbed(PChat, erTok)
	if err != nil || !strings.Contains(string(builtTok), `[101,102,103]`) {
		t.Fatalf("openai token embed build failed: %s err=%v", builtTok, err)
	}
}
