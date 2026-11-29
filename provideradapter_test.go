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
