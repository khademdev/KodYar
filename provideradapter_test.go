// تست‌های لایه‌ی آداپتر سرویس‌دهنده (فاز ۲):
//   - آداپتر OpenAI-compatible باید «صفر تغییر رفتار» داشته باشد (بدنه/آدرس/هدر
//     و معنای رویدادهای استریم یکسان با کد قبلی).
//   - آداپتر Anthropic Messages باید ابزار/thinking/usage/cache را درست نگاشت
//     کند و استریم ناقص یا JSON خراب باعث اجرای هیچ ابزاری نشود.
//
// همه‌ی تست‌های شبکه با httptest فیک هستند؛ هیچ کلید واقعی لازم نیست.
package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// sseServer یک سرور فیک SSE می‌سازد که بدنه‌ی داده‌شده را یک‌جا می‌نویسد.
func sseServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// collectEvents رویدادهای یک استریم را با آداپتر داده‌شده جمع می‌کند.
func collectEvents(t *testing.T, ad providerAdapter, body string) ([]streamEvent, error) {
	t.Helper()
	srv := sseServer(t, body)
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var events []streamEvent
	err = ad.Decode(context.Background(), resp.Body, func(ev streamEvent) { events = append(events, ev) })
	return events, err
}

// joinEvents متن رویدادهای یک نوع را به هم می‌چسباند.
func joinEvents(events []streamEvent, kind streamEventKind) string {
	var b strings.Builder
	for _, ev := range events {
		if ev.Kind == kind {
			b.WriteString(ev.Text)
		}
	}
	return b.String()
}

// aggregateTool آرگومان‌های یک ایندکس را مثل حلقه‌ی ایجنت جمع می‌کند.
func aggregateTool(events []streamEvent, index int) (id, name, args string) {
	for _, ev := range events {
		if ev.Kind != streamEventTool || ev.Index != index {
			continue
		}
		if ev.ToolID != "" {
			id = ev.ToolID
		}
		if ev.ToolName != "" {
			name = ev.ToolName
		}
		args += ev.ToolArgs
	}
	return id, name, args
}

// ---------------------------------------------------------------- OpenAI adapter

// TestOpenAIAdapterZeroBehaviorChange بدنه‌ی درخواست آداپتر باید همان
// json.Marshal(chatRequest) قبلی باشد و آدرس/هدرها هم تغییر نکرده باشند.
func TestOpenAIAdapterZeroBehaviorChange(t *testing.T) {
	temp := 0.4
	tools := agentToolDefs()[:2]
	msgs := []chatMessage{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}}
	in := adapterRequest{
		Model:           "gpt-x",
		Messages:        msgs,
		Stream:          true,
		Temperature:     &temp,
		MaxTokens:       512,
		ReasoningEffort: "low",
		Tools:           tools,
		StreamOptions:   &chatStreamOptions{IncludeUsage: true},
	}
	got, err := openAIAdapter{}.BuildRequest(in)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(chatRequest{
		Model:           "gpt-x",
		Messages:        msgs,
		Stream:          true,
		Temperature:     &temp,
		MaxTokens:       512,
		ReasoningEffort: "low",
		Tools:           tools,
		StreamOptions:   &chatStreamOptions{IncludeUsage: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("adapter body changed:\n got: %s\nwant: %s", got, want)
	}
	if ep := (openAIAdapter{}).Endpoint("https://api.example.com/v1/"); ep != "https://api.example.com/v1/chat/completions" {
		t.Fatalf("endpoint = %q", ep)
	}
	h := openAIAdapter{}.Headers("sk-1")
	if h["Authorization"] != "Bearer sk-1" || h["Accept"] != "text/event-stream" {
		t.Fatalf("headers = %v", h)
	}
	if h := (openAIAdapter{}).Headers(""); h["Authorization"] != "" {
		t.Fatalf("no-key provider must not send Authorization: %v", h)
	}
}

// TestOpenAIAdapterCacheHints نشانه‌ی کش فقط وقتی روشن است که درخواست آن را
// بخواهد — همان رفتار withPromptCacheHints.
func TestOpenAIAdapterCacheHints(t *testing.T) {
	in := adapterRequest{Model: "m", Messages: []chatMessage{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}}, Stream: true, CacheControl: true}
	body, err := openAIAdapter{}.BuildRequest(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"cache_control":{"type":"ephemeral"}`) {
		t.Fatalf("cache hint missing: %s", body)
	}
	in.CacheControl = false
	body, _ = openAIAdapter{}.BuildRequest(in)
	if strings.Contains(string(body), "cache_control") {
		t.Fatalf("cache hint must be absent when disabled: %s", body)
	}
}

// TestOpenAIAdapterDecodeEvents استریم chat/completions → رویدادهای عمومی.
func TestOpenAIAdapterDecodeEvents(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"think "}}]}`,
		`data: {"choices":[{"delta":{"content":"Hel"}}]}`,
		`data: {"choices":[{"delta":{"content":"lo"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"list_dir","arguments":"{\"pa"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\".\"}"}}]}}]}`,
		`data: {"choices":[{"finish_reason":"tool_calls","delta":{}}]}`,
		`data: {"usage":{"prompt_tokens":11,"completion_tokens":7},"choices":[]}`,
		`data: [DONE]`,
		``,
	}, "\n\n")
	events, err := collectEvents(t, openAIAdapter{}, body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := joinEvents(events, streamEventContent); got != "Hello" {
		t.Errorf("content = %q", got)
	}
	if got := joinEvents(events, streamEventThinking); got != "think " {
		t.Errorf("thinking = %q", got)
	}
	id, name, args := aggregateTool(events, 0)
	if id != "call_1" || name != "list_dir" || args != `{"path":"."}` {
		t.Errorf("tool = (%q,%q,%q)", id, name, args)
	}
	var finish string
	var usage *sseUsage
	for _, ev := range events {
		if ev.Kind == streamEventFinish {
			finish = ev.Finish
		}
		if ev.Kind == streamEventUsage {
			usage = ev.Usage
		}
	}
	if finish != "tool_calls" {
		t.Errorf("finish = %q", finish)
	}
	if usage == nil || usage.prompt() != 11 || usage.completion() != 7 {
		t.Errorf("usage = %+v", usage)
	}
}

// TestOpenAIAdapterMalformedStreamIgnoresGarbage خطوط نامعتبر نباید استریم را
// بشکنند (رفتار قبلی readSSEChunks).
func TestOpenAIAdapterMalformedStreamIgnoresGarbage(t *testing.T) {
	body := "data: not-json\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"
	events, err := collectEvents(t, openAIAdapter{}, body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := joinEvents(events, streamEventContent); got != "ok" {
		t.Fatalf("content = %q", got)
	}
}

// TestOpenAIAdapterModelError خطای مدل داخل استریم → رویداد خطا و توقف.
func TestOpenAIAdapterModelError(t *testing.T) {
	body := "data: {\"error\":{\"message\":\"rate limited\"}}\n\n"
	events, err := collectEvents(t, openAIAdapter{}, body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(events) != 1 || events[0].Kind != streamEventModelError || events[0].Text != "rate limited" {
		t.Fatalf("events = %+v", events)
	}
}

// ---------------------------------------------------------------- Anthropic adapter

// TestAnthropicAdapterSelection انتخاب آداپتر بر اساس نوع Provider.
func TestAnthropicAdapterSelection(t *testing.T) {
	cases := []struct {
		name string
		p    *Provider
		want string
	}{
		{"default", &Provider{BaseURL: "https://api.openai.com/v1"}, providerAPITypeOpenAI},
		{"explicit anthropic", &Provider{API: "anthropic", BaseURL: "https://api.anthropic.com/v1"}, providerAPITypeAnthropic},
		{"host detection", &Provider{BaseURL: "https://api.anthropic.com/v1"}, providerAPITypeAnthropic},
		{"explicit openai wins on anthropic host", &Provider{API: "openai", BaseURL: "https://api.anthropic.com/v1"}, providerAPITypeOpenAI},
		{"nil provider", nil, providerAPITypeOpenAI},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := providerAdapterFor(c.p).Name(); got != c.want {
				t.Fatalf("adapter = %q, want %q", got, c.want)
			}
		})
	}
	if _, err := normalizeProviderAPIType("gemini"); err == nil {
		t.Fatal("unknown api type must be rejected (fail closed)")
	}
}

// TestAnthropicAdapterBuildRequest تاریخچه‌ی داخلی → Messages API.
func TestAnthropicAdapterBuildRequest(t *testing.T) {
	tc := apiToolCall{ID: "toolu_1", Type: "tool_use"}
	tc.Function.Name = "read_file"
	tc.Function.Arguments = `{"path":"a.go"}`
	msgs := []chatMessage{
		{Role: "system", Content: "SYSTEM RULES"},
		{Role: "user", Content: []contentPart{
			{Type: "text", Text: "look at this"},
			{Type: "image_url", ImageURL: &imageRef{URL: "data:image/png;base64,QUJD"}},
		}},
		{Role: "assistant", Content: "reading", ToolCalls: []apiToolCall{tc}},
		{Role: "tool", ToolCallID: "toolu_1", Content: "file body"},
		{Role: "tool", ToolCallID: "toolu_2", Content: "second"},
	}
	in := adapterRequest{
		Model: "claude-x", Messages: msgs, Stream: true, MaxTokens: 1024,
		Tools:        agentToolDefs()[:1],
		CacheControl: true,
	}
	body, err := anthropicAdapter{}.BuildRequest(in)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Model     string `json:"model"`
		MaxTokens int    `json:"max_tokens"`
		Stream    bool   `json:"stream"`
		System    []struct {
			Type         string            `json:"type"`
			Text         string            `json:"text"`
			CacheControl *cacheControlHint `json:"cache_control"`
		} `json:"system"`
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string                 `json:"type"`
				Text      string                 `json:"text"`
				ID        string                 `json:"id"`
				Name      string                 `json:"name"`
				Input     map[string]interface{} `json:"input"`
				ToolUseID string                 `json:"tool_use_id"`
				Source    *struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name         string                 `json:"name"`
			InputSchema  map[string]interface{} `json:"input_schema"`
			CacheControl *cacheControlHint      `json:"cache_control"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, body)
	}
	if got.Model != "claude-x" || got.MaxTokens != 1024 || !got.Stream {
		t.Fatalf("header fields wrong: %+v", got)
	}
	if len(got.System) != 1 || got.System[0].Text != "SYSTEM RULES" || got.System[0].CacheControl == nil {
		t.Fatalf("system block wrong: %+v", got.System)
	}
	if len(got.Messages) != 3 {
		t.Fatalf("messages = %d, want 3 (user, assistant, merged tool results): %s", len(got.Messages), body)
	}
	// user: text + image
	user := got.Messages[0]
	if user.Role != "user" || len(user.Content) != 2 || user.Content[0].Text != "look at this" {
		t.Fatalf("user message wrong: %+v", user)
	}
	if user.Content[1].Type != "image" || user.Content[1].Source == nil ||
		user.Content[1].Source.Type != "base64" || user.Content[1].Source.MediaType != "image/png" || user.Content[1].Source.Data != "QUJD" {
		t.Fatalf("image block wrong: %+v", user.Content[1])
	}
	// assistant: text + tool_use with parsed input
	as := got.Messages[1]
	if as.Role != "assistant" || len(as.Content) != 2 {
		t.Fatalf("assistant message wrong: %+v", as)
	}
	if as.Content[1].Type != "tool_use" || as.Content[1].ID != "toolu_1" || as.Content[1].Name != "read_file" ||
		as.Content[1].Input["path"] != "a.go" {
		t.Fatalf("tool_use block wrong: %+v", as.Content[1])
	}
	// tool results: merged into ONE user message (API requirement)
	tr := got.Messages[2]
	if tr.Role != "user" || len(tr.Content) != 2 {
		t.Fatalf("tool results must be one user message with both blocks: %+v", tr)
	}
	if tr.Content[0].Type != "tool_result" || tr.Content[0].ToolUseID != "toolu_1" || tr.Content[0].Text != "" {
		t.Fatalf("tool_result 1 wrong: %+v", tr.Content[0])
	}
	if tr.Content[1].ToolUseID != "toolu_2" {
		t.Fatalf("tool_result 2 wrong: %+v", tr.Content[1])
	}
	if len(got.Tools) != 1 || got.Tools[0].Name == "" || got.Tools[0].InputSchema == nil {
		t.Fatalf("tools wrong: %+v", got.Tools)
	}
	if got.Tools[0].CacheControl == nil {
		t.Fatal("last tool must carry the cache hint")
	}
	if ep := (anthropicAdapter{}).Endpoint("https://api.anthropic.com/v1/"); ep != "https://api.anthropic.com/v1/messages" {
		t.Fatalf("endpoint = %q", ep)
	}
	h := anthropicAdapter{}.Headers("k")
	if h["x-api-key"] != "k" || h["anthropic-version"] != anthropicVersion {
		t.Fatalf("headers = %v", h)
	}
	if caps := (anthropicAdapter{}).Capabilities(); caps.ReasoningEffort || !caps.NativeTools || !caps.StreamUsage {
		t.Fatalf("capabilities wrong: %+v", caps)
	}
}

// TestAnthropicAdapterEmptyHistory fail-closed: بدون پیام چیزی ارسال نمی‌شود.
func TestAnthropicAdapterEmptyHistory(t *testing.T) {
	if _, err := (anthropicAdapter{}).BuildRequest(adapterRequest{Model: "m", Stream: true, Messages: []chatMessage{{Role: "system", Content: "only system"}}}); err == nil {
		t.Fatal("system-only history must not produce a request")
	}
}

// TestAnthropicAdapterDecode استریم کامل Messages API.
func TestAnthropicAdapterDecode(t *testing.T) {
	body := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"usage":{"input_tokens":25,"output_tokens":1}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Done "}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"here"}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_9","name":"glob"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"pat"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"tern\":\"**/*.go\"}"}}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	events, err := collectEvents(t, anthropicAdapter{}, body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := joinEvents(events, streamEventContent); got != "Done here" {
		t.Errorf("content = %q", got)
	}
	if got := joinEvents(events, streamEventThinking); got != "hmm" {
		t.Errorf("thinking = %q", got)
	}
	id, name, args := aggregateTool(events, 2)
	if id != "toolu_9" || name != "glob" || args != `{"pattern":"**/*.go"}` {
		t.Errorf("tool = (%q,%q,%q)", id, name, args)
	}
	var finish string
	var prompt, completion int64
	for _, ev := range events {
		switch ev.Kind {
		case streamEventFinish:
			finish = ev.Finish
		case streamEventUsage:
			if ev.Usage.prompt() > prompt {
				prompt = ev.Usage.prompt()
			}
			if ev.Usage.completion() > completion {
				completion = ev.Usage.completion()
			}
		}
	}
	if finish != "tool_calls" {
		t.Errorf("finish = %q, want tool_calls (stop_reason=tool_use)", finish)
	}
	if prompt != 25 || completion != 42 {
		t.Errorf("usage = (%d,%d)", prompt, completion)
	}
}

// ------------------------------------------------ Anthropic: سرتاسری با سرور جعلی

// anthropicFakeModel یک سرور HTTP جعلی Messages API است: بدنه‌ی خام، هدرها و
// مسیر هر درخواست را نگه می‌دارد و برای هر درخواست یک استریم SSE از
// فیلم‌نامه می‌نویسد — تا آداپتر روی سیم واقعی سنجیده شود، نه روی رشته‌ی دستی.
type anthropicFakeModel struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	reqs    []anthropicRequest
	raws    [][]byte
	paths   []string
	headers []http.Header
	streams []string
}

func newAnthropicFakeModel(t *testing.T, streams ...string) *anthropicFakeModel {
	t.Helper()
	m := &anthropicFakeModel{t: t, streams: streams}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *anthropicFakeModel) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	var req anthropicRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, `{"type":"error","error":{"message":"bad body"}}`, http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	idx := len(m.reqs)
	m.reqs = append(m.reqs, req)
	m.raws = append(m.raws, raw)
	m.paths = append(m.paths, r.URL.Path)
	m.headers = append(m.headers, r.Header.Clone())
	stream := ""
	if idx < len(m.streams) {
		stream = m.streams[idx]
	}
	m.mu.Unlock()

	if r.Method != http.MethodPost || r.URL.Path != "/messages" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, stream)
}

func (m *anthropicFakeModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.reqs)
}

func (m *anthropicFakeModel) request(i int) anthropicRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reqs[i]
}

// anthropicSSE یک رویداد SSE با نام و payload می‌سازد (همان قالب Messages API).
func anthropicSSE(name string, payload map[string]interface{}) string {
	raw, _ := json.Marshal(payload)
	return "event: " + name + "\ndata: " + string(raw) + "\n\n"
}

// anthropicToolUseSSE یک دور کامل مدل با فراخوانی ابزار: id/name در
// content_block_start و آرگومان‌ها تکه‌تکه در input_json_delta (مثل واقعیت).
func anthropicToolUseSSE(id, name string, argParts ...string) string {
	var b strings.Builder
	b.WriteString(anthropicSSE("message_start", map[string]interface{}{
		"type":    "message_start",
		"message": map[string]interface{}{"usage": map[string]interface{}{"input_tokens": 41, "output_tokens": 1}},
	}))
	b.WriteString(anthropicSSE("content_block_start", map[string]interface{}{
		"type": "content_block_start", "index": 0,
		"content_block": map[string]interface{}{"type": "tool_use", "id": id, "name": name},
	}))
	for _, part := range argParts {
		b.WriteString(anthropicSSE("content_block_delta", map[string]interface{}{
			"type": "content_block_delta", "index": 0,
			"delta": map[string]interface{}{"type": "input_json_delta", "partial_json": part},
		}))
	}
	b.WriteString(anthropicSSE("message_delta", map[string]interface{}{
		"type":  "message_delta",
		"delta": map[string]interface{}{"stop_reason": "tool_use"},
		"usage": map[string]interface{}{"output_tokens": 17},
	}))
	b.WriteString(anthropicSSE("message_stop", map[string]interface{}{"type": "message_stop"}))
	return b.String()
}

// anthropicTextSSE یک دور متنی با stop_reason دلخواه.
func anthropicTextSSE(text, stopReason string) string {
	var b strings.Builder
	b.WriteString(anthropicSSE("message_start", map[string]interface{}{
		"type":    "message_start",
		"message": map[string]interface{}{"usage": map[string]interface{}{"input_tokens": 55, "output_tokens": 1}},
	}))
	b.WriteString(anthropicSSE("content_block_start", map[string]interface{}{
		"type": "content_block_start", "index": 0,
		"content_block": map[string]interface{}{"type": "text", "text": ""},
	}))
	b.WriteString(anthropicSSE("content_block_delta", map[string]interface{}{
		"type": "content_block_delta", "index": 0,
		"delta": map[string]interface{}{"type": "text_delta", "text": text},
	}))
	b.WriteString(anthropicSSE("message_delta", map[string]interface{}{
		"type":  "message_delta",
		"delta": map[string]interface{}{"stop_reason": stopReason},
		"usage": map[string]interface{}{"output_tokens": 9},
	}))
	b.WriteString(anthropicSSE("message_stop", map[string]interface{}{"type": "message_stop"}))
	return b.String()
}

// TestAnthropicAdapterEndToEndToolLoop کل مسیر را روی بدنه‌ی واقعی درخواست و
// پاسخ می‌سنجد: درخواست اول به /messages با هدرهای Anthropic می‌رود، پاسخ SSE
// با tool_use + input_json_delta + stop_reason=tool_use رمزگشایی می‌شود، ابزار
// واقعاً اجرا می‌شود، و درخواست دوم assistant/tool_use و user/tool_result را با
// همان id و آرگومان کامل‌شده می‌فرستد تا دور بعدی با end_turn تمام شود.
func TestAnthropicAdapterEndToEndToolLoop(t *testing.T) {
	model := newAnthropicFakeModel(t,
		anthropicToolUseSSE("toolu_e2e", "list_dir", `{"pa`, `th":"."}`),
		anthropicTextSSE("فهرست را دیدم.", "end_turn"),
	)
	a := chatAppOnServer(t, model.srv.URL)
	enc, err := encryptString("sk-ant-e2e")
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.settings.Providers[0].API = providerAPITypeAnthropic
	a.settings.Providers[0].NoKey = false
	a.settings.APIKeys[a.settings.Providers[0].ID] = enc
	a.mu.Unlock()

	env := initE2E(t, a)
	env.writeFile("calc.go", "package pw\n")
	conv := env.send("فایل‌های پروژه را فهرست کن.")

	if model.count() != 2 {
		t.Fatalf("expected exactly 2 Anthropic requests (tool round + final), got %d", model.count())
	}
	// ابزار از مسیر بومی واقعاً اجرا شد و نتیجه در گفتگو نشست.
	if res := env.toolResult(t, "toolu_e2e"); !strings.Contains(res, "calc.go") {
		t.Fatalf("tool result did not reach the conversation: %q", res)
	}
	if got := lastAssistant(conv); !strings.Contains(got, "فهرست را دیدم.") {
		t.Fatalf("final assistant text = %q", got)
	}
	if env.lastAborted(t) {
		t.Fatal("end_turn must finish the turn, not abort it")
	}

	// سیم: مسیر و هدرهای هر دو درخواست.
	for i := 0; i < model.count(); i++ {
		if model.paths[i] != "/messages" {
			t.Errorf("request %d path = %q, want /messages", i, model.paths[i])
		}
		h := model.headers[i]
		if h.Get("x-api-key") != "sk-ant-e2e" || h.Get("anthropic-version") != anthropicVersion {
			t.Errorf("request %d headers = %v", i, h)
		}
		if h.Get("Content-Type") != "application/json" {
			t.Errorf("request %d content type = %q", i, h.Get("Content-Type"))
		}
	}

	// درخواست اول: system جدا، tools با input_schema، هیچ tool_use/tool_result.
	first := model.request(0)
	if first.Model != "llama3.2" || !first.Stream || first.MaxTokens <= 0 {
		t.Errorf("first request header fields wrong: model=%q stream=%v max_tokens=%d", first.Model, first.Stream, first.MaxTokens)
	}
	if len(first.System) == 0 || first.System[0].Text == "" {
		t.Errorf("first request must carry the system prompt separately: %+v", first.System)
	}
	if len(first.Tools) == 0 {
		t.Fatal("first request must offer tools")
	}
	for _, tool := range first.Tools {
		if tool.Name == "" || tool.InputSchema == nil {
			t.Errorf("tool must have name and input_schema: %+v", tool)
		}
	}
	if len(first.Messages) != 1 || first.Messages[0].Role != "user" {
		t.Fatalf("first request messages = %+v, want one user message", first.Messages)
	}
	for _, blk := range first.Messages[0].Content {
		if blk.Type == "tool_use" || blk.Type == "tool_result" {
			t.Errorf("first request must not contain %q blocks", blk.Type)
		}
	}

	// درخواست دوم: assistant/tool_use با آرگومان کامل‌شده، سپس user/tool_result.
	second := model.request(1)
	if len(second.Messages) != 3 {
		t.Fatalf("second request messages = %d, want 3 (user, assistant, user): %s", len(second.Messages), model.raws[1])
	}
	for i := 1; i < len(second.Messages); i++ {
		if second.Messages[i].Role == second.Messages[i-1].Role {
			t.Fatalf("Messages API requires alternating roles: %+v", second.Messages)
		}
	}
	as := second.Messages[1]
	if as.Role != "assistant" || len(as.Content) != 1 {
		t.Fatalf("assistant message wrong: %+v", as)
	}
	use := as.Content[0]
	if use.Type != "tool_use" || use.ID != "toolu_e2e" || use.Name != "list_dir" {
		t.Fatalf("tool_use block wrong: %+v", use)
	}
	if got := strings.TrimSpace(string(use.Input)); got != `{"path":"."}` {
		t.Fatalf("input_json_delta chunks must reassemble into the tool input, got %q", got)
	}
	tr := second.Messages[2]
	if tr.Role != "user" || len(tr.Content) != 1 || tr.Content[0].Type != "tool_result" {
		t.Fatalf("tool results must be one user message: %+v", tr)
	}
	if tr.Content[0].ToolUseID != "toolu_e2e" || !strings.Contains(tr.Content[0].Content, "calc.go") {
		t.Fatalf("tool_result block wrong: %+v", tr.Content[0])
	}
}

// TestAnthropicStopReasonMapping نگاشت stop_reason → finish_reason داخلی.
func TestAnthropicStopReasonMapping(t *testing.T) {
	cases := map[string]string{
		"end_turn": "stop", "stop_sequence": "stop", "tool_use": "tool_calls", "max_tokens": "length", "weird": "weird", "": "stop",
	}
	for in, want := range cases {
		if got := anthropicStopReason(in); got != want {
			t.Errorf("anthropicStopReason(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAnthropicAdapterErrorEvent رویداد error داخل استریم → خطای مدل و توقف.
func TestAnthropicAdapterErrorEvent(t *testing.T) {
	body := "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"
	events, err := collectEvents(t, anthropicAdapter{}, body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(events) != 1 || events[0].Kind != streamEventModelError || events[0].Text != "Overloaded" {
		t.Fatalf("events = %+v", events)
	}
}

// TestAnthropicAdapterTruncatedStream استریم ناقص (بدون message_stop) نباید
// خطا بدهد — همان قرارداد مسیر OpenAI؛ حلقه خودش «قطع» را تشخیص می‌دهد.
func TestAnthropicAdapterTruncatedStream(t *testing.T) {
	body := "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n"
	events, err := collectEvents(t, anthropicAdapter{}, body)
	if err != nil {
		t.Fatalf("truncated stream must not be a hard error: %v", err)
	}
	if got := joinEvents(events, streamEventContent); got != "partial" {
		t.Fatalf("content = %q", got)
	}
}

// TestAnthropicAdapterMalformedToolJSON آرگومان نیمه‌کاره/خراب فقط به‌صورت متن
// منتقل می‌شود و همان parseToolArgs دقیق، خطای انگلیسی به مدل می‌دهد — هیچ
// ابزاری اجرا نمی‌شود.
func TestAnthropicAdapterMalformedToolJSON(t *testing.T) {
	body := "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t1\",\"name\":\"read_file\"}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"path\\\":\"}}\n\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"max_tokens\"}}\n\n"
	events, err := collectEvents(t, anthropicAdapter{}, body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	_, name, args := aggregateTool(events, 0)
	if name != "read_file" || args != `{"path":` {
		t.Fatalf("tool = (%q,%q)", name, args)
	}
	finish := ""
	for _, ev := range events {
		if ev.Kind == streamEventFinish {
			finish = ev.Finish
		}
	}
	if finish != "length" {
		t.Fatalf("finish = %q, want length (max_tokens)", finish)
	}
	if _, perr := parseToolArgs(args, finish == "length"); perr == nil {
		t.Fatal("malformed tool JSON must be rejected before execution")
	} else if !strings.Contains(perr.Error(), "truncated") {
		t.Fatalf("error must explain truncation: %v", perr)
	}
}

// TestFallbackEligibleStatus فقط خطاهای موقت ارزش تلاش با مدل جایگزین دارند.
func TestFallbackEligibleStatus(t *testing.T) {
	for _, code := range []int{408, 409, 425, 429, 500, 502, 503, 504, 529} {
		if !fallbackEligibleStatus(code) {
			t.Errorf("%d must be fallback-eligible", code)
		}
	}
	for _, code := range []int{200, 400, 401, 403, 404, 413, 422} {
		if fallbackEligibleStatus(code) {
			t.Errorf("%d must not be fallback-eligible", code)
		}
	}
}

// TestSetProviderAdapter متد bound تنظیم نوع API/مدل جایگزین.
func TestSetProviderAdapter(t *testing.T) {
	a := newTestApp(t)
	a.mu.Lock()
	a.settings.Providers = append(a.settings.Providers, Provider{ID: "p1", Name: "demo", BaseURL: "https://api.example.com/v1", Models: []string{"m1"}})
	a.mu.Unlock()

	got, err := a.SetProviderAdapter("p1", "anthropic", " claude-fallback ")
	if err != nil {
		t.Fatal(err)
	}
	if got.API != providerAPITypeAnthropic || got.FallbackModel != "claude-fallback" {
		t.Fatalf("provider = %+v", got)
	}
	a.mu.Lock()
	stored := a.findProvider("p1")
	api, fb := stored.API, stored.FallbackModel
	a.mu.Unlock()
	if api != providerAPITypeAnthropic || fb != "claude-fallback" {
		t.Fatalf("stored = (%q,%q)", api, fb)
	}
	if _, err := a.SetProviderAdapter("p1", "bogus", ""); err == nil {
		t.Fatal("unknown api type must be rejected")
	}
	if _, err := a.SetProviderAdapter("nope", "openai", ""); err == nil {
		t.Fatal("unknown provider must be rejected")
	}
}
