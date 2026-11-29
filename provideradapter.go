// provideradapter.go — لایه‌ی آداپتر سرویس‌دهنده.
//
// تا پیش از این فایل، حلقه‌ی ایجنت خودش قالب SSE از نوع chat/completions را
// می‌شناخت و برای هر سرویس‌دهنده شرط می‌گذاشت. اکنون همه‌ی دانستنی‌های قالب
// (Endpoint، هدرها، بدنه، تجزیه‌ی استریم، نگاشت فراخوانی ابزار، usage) پشت
// interface زیر است و حلقه فقط رویدادهای عمومی (streamEvent) را می‌بیند:
//
//	providerAdapter
//	  ├── openAIAdapter    — سازگار با /chat/completions (پیش‌فرض، صفر تغییر رفتار)
//	  └── anthropicAdapter — Anthropic Messages API (/v1/messages)
//
// انتخاب آداپتر در providerAdapterFor: فیلد API در تنظیمات Provider
// («anthropic» صریح) یا تشخیص میزبان api.anthropic.com.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// ---------------------------------------------------------------- قرارداد آداپتر

// providerCapabilities قابلیت‌های واقعی یک قالب API. حلقه فقط از همین‌ها
// برای فعال/غیرفعال کردن پارامترهای اختیاری استفاده می‌کند.
type providerCapabilities struct {
	NativeTools     bool // فراخوانی تابع بومی (tools/tool_use)
	StreamUsage     bool // usage واقعی در استریم
	ReasoningEffort bool // پارامتر reasoning_effort
	PromptCache     bool // نشانه‌های cache_control
	Images          bool // ورودی تصویر در همان پیام
}

// adapterRequest ورودی عمومی ساخت درخواست — مستقل از قالب سیم.
type adapterRequest struct {
	Model           string
	Messages        []chatMessage
	Stream          bool
	Temperature     *float64
	MaxTokens       int
	ReasoningEffort string
	Tools           []toolDef
	// StreamOptions فقط وقتی پر می‌شود که هم آداپتر و هم Provider آن را
	// پشتیبانی کنند؛ صفر بودنش یعنی «این پارامتر فرستاده نشود».
	StreamOptions *chatStreamOptions
	// CacheControl یعنی نشانه‌های کش پرامپت روی کپی ارسالی گذاشته شوند.
	CacheControl bool
}

// streamEventKind نوع رویداد عمومی استریم.
type streamEventKind int

const (
	streamEventContent    streamEventKind = iota // متن قابل‌نمایش
	streamEventThinking                          // reasoning/thinking
	streamEventTool                              // دلتای یک فراخوانی ابزار (بر اساس Index)
	streamEventUsage                             // usage واقعی
	streamEventFinish                            // finish_reason
	streamEventModelError                        // خطای مدل داخل استریم (متن)
)

// streamEvent یک رویداد مستقل از قالب. حلقه‌ی ایجنت فقط همین را می‌بیند.
type streamEvent struct {
	Kind streamEventKind
	Text string
	// Tool فقط برای streamEventTool: شناسه/نام ممکن است فقط در دلتای اول
	// بیایند و آرگومان‌ها تکه‌تکه؛ حلقه بر اساس Index انباشت می‌کند.
	Index    int
	ToolID   string
	ToolName string
	ToolArgs string
	Usage    *sseUsage
	Finish   string
}

// providerAdapter قرارداد یک قالب API سرویس‌دهنده.
type providerAdapter interface {
	Name() string
	Capabilities() providerCapabilities
	// Endpoint آدرس نهایی POST برای این baseURL.
	Endpoint(baseURL string) string
	// Headers هدرهای لازم (بدون Content-Type عمومی).
	Headers(apiKey string) map[string]string
	// BuildRequest بدنه‌ی JSON درخواست.
	BuildRequest(in adapterRequest) ([]byte, error)
	// Decode استریم را می‌خواند و رویدادها را به onEvent می‌دهد. پایان
	// طبیعی استریم (حتی بدون سیگنال پایانی) nil برمی‌گرداند؛ لغو ctx خطای
	// ctx را برمی‌گرداند.
	Decode(ctx context.Context, r io.Reader, onEvent func(streamEvent)) error
}

// ---------------------------------------------------------------- انتخاب آداپتر

// providerAdapterFor آداپتر مناسب یک Provider را برمی‌گرداند. پیش‌فرض
// سازگار با OpenAI است؛ فقط «anthropic» صریح (یا میزبان api.anthropic.com
// بدون تنظیم صریح) Messages API را انتخاب می‌کند — هیچ Provider موجودی
// بی‌دلیل تغییر رفتار نمی‌دهد.
func providerAdapterFor(provider *Provider) providerAdapter {
	kind := ""
	baseURL := ""
	if provider != nil {
		kind = strings.ToLower(strings.TrimSpace(provider.API))
		baseURL = strings.ToLower(provider.BaseURL)
	}
	if kind == "" && strings.Contains(baseURL, "api.anthropic.com") {
		kind = providerAPITypeAnthropic
	}
	if kind == providerAPITypeAnthropic {
		return anthropicAdapter{}
	}
	return openAIAdapter{}
}

const (
	providerAPITypeOpenAI    = "openai"
	providerAPITypeAnthropic = "anthropic"
)

// normalizeProviderAPIType مقدار ذخیره‌شده را به نوع شناخته‌شده تبدیل می‌کند
// (خالی = سازگار با OpenAI؛ مقدار ناشناخته رد می‌شود).
func normalizeProviderAPIType(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", providerAPITypeOpenAI:
		return providerAPITypeOpenAI, nil
	case providerAPITypeAnthropic:
		return providerAPITypeAnthropic, nil
	}
	return "", errors.New("unknown provider API type: " + v + " (use \"openai\" or \"anthropic\")")
}

// ---------------------------------------------------------------- SSE مشترک

// scanSSEData خطوط SSE را می‌خواند و داده‌ی هر خط data: را به onData می‌دهد؛
// onData با true خواندن را تمام می‌کند. [DONE] سیگنال پایان است و داده‌ی
// خالی نادیده گرفته می‌شود. این تابع تنها اسکنر SSE برنامه است (هم
// chat/completions و هم Messages API از آن رد می‌شوند).
func scanSSEData(ctx context.Context, r io.Reader, onData func(data string) (stop bool)) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			return nil
		}
		if onData != nil && onData(data) {
			return nil
		}
	}
	return scanner.Err()
}

// ---------------------------------------------------------------- آداپتر OpenAI-compatible

// openAIAdapter قالب /chat/completions — همان کد و ساختارهای قبلی؛ خروجی
// درخواست بایت‌به‌بایت مثل قبل است.
type openAIAdapter struct{}

func (openAIAdapter) Name() string { return providerAPITypeOpenAI }

func (openAIAdapter) Capabilities() providerCapabilities {
	return providerCapabilities{NativeTools: true, StreamUsage: true, ReasoningEffort: true, PromptCache: true, Images: true}
}

func (openAIAdapter) Endpoint(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + "/chat/completions"
}

func (openAIAdapter) Headers(apiKey string) map[string]string {
	h := map[string]string{"Accept": "text/event-stream"}
	if apiKey != "" {
		h["Authorization"] = "Bearer " + apiKey
	}
	return h
}

func (a openAIAdapter) BuildRequest(in adapterRequest) ([]byte, error) {
	reqBody := chatRequest{
		Model:           in.Model,
		Messages:        in.Messages,
		Stream:          in.Stream,
		MaxTokens:       in.MaxTokens,
		Temperature:     in.Temperature,
		ReasoningEffort: in.ReasoningEffort,
		Tools:           in.Tools,
		StreamOptions:   in.StreamOptions,
	}
	if in.CacheControl {
		reqBody, _ = withPromptCacheHints(reqBody)
	}
	return json.Marshal(reqBody)
}

// Decode چانک‌های chat/completions را به رویداد عمومی تبدیل می‌کند —
// همان معنایی که قبلاً داخل حلقه بود (delta، reasoning، tool_calls، usage،
// finish_reason، error) و هیچ‌کدام از تصمیم‌های حلقه (ذخیره‌ی جزئی، تلاش
// مجدد، ابزار نامعتبر) این‌جا نیست.
func (openAIAdapter) Decode(ctx context.Context, r io.Reader, onEvent func(streamEvent)) error {
	return readSSEChunks(ctx, r, func(chunk sseChunk) bool {
		if chunk.Error != nil && chunk.Error.Message != "" {
			onEvent(streamEvent{Kind: streamEventModelError, Text: chunk.Error.Message})
			return true
		}
		if chunk.Usage != nil {
			onEvent(streamEvent{Kind: streamEventUsage, Usage: chunk.Usage})
		}
		for _, ch := range chunk.Choices {
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				onEvent(streamEvent{Kind: streamEventFinish, Finish: *ch.FinishReason})
			}
			rc := ch.Delta.ReasoningContent
			if rc == "" {
				rc = ch.Delta.Reasoning
			}
			if rc != "" {
				onEvent(streamEvent{Kind: streamEventThinking, Text: rc})
			}
			if ch.Delta.Content != "" {
				onEvent(streamEvent{Kind: streamEventContent, Text: ch.Delta.Content})
			}
			for _, tc := range ch.Delta.ToolCalls {
				onEvent(streamEvent{
					Kind:     streamEventTool,
					Index:    tc.Index,
					ToolID:   tc.ID,
					ToolName: tc.Function.Name,
					ToolArgs: tc.Function.Arguments,
				})
			}
		}
		return false
	})
}

// ---------------------------------------------------------------- آداپتر Anthropic

// anthropicVersion نسخه‌ی Messages API که این آداپتر با آن نوشته شده است.
const anthropicVersion = "2023-06-01"

// anthropicDefaultMaxTokens سقف خروجی وقتی تنظیمات مقداری ندارد — Messages
// API این فیلد را الزامی می‌داند.
const anthropicDefaultMaxTokens = 8192

type anthropicAdapter struct{}

func (anthropicAdapter) Name() string { return providerAPITypeAnthropic }

// Capabilities: Messages API ابزار بومی، usage استریمی و thinking دارد، اما
// پارامتر reasoning_effort ندارد؛ کش پرامپت با cache_control پشتیبانی
// می‌شود و تصویر base64 هم پذیرفته می‌شود.
func (anthropicAdapter) Capabilities() providerCapabilities {
	return providerCapabilities{NativeTools: true, StreamUsage: true, ReasoningEffort: false, PromptCache: true, Images: true}
}

// Endpoint آدرس Messages API. کاربر BaseURL را با /v1 وارد می‌کند
// (https://api.anthropic.com/v1) و این‌جا فقط /messages اضافه می‌شود.
func (anthropicAdapter) Endpoint(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + "/messages"
}

func (anthropicAdapter) Headers(apiKey string) map[string]string {
	return map[string]string{
		"Accept":            "text/event-stream",
		"x-api-key":         apiKey,
		"anthropic-version": anthropicVersion,
	}
}

// ---- قالب سیم Anthropic

type anthropicBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// tool_use
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
	// tool_result
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   string `json:"content,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
	// image
	Source *anthropicImageSource `json:"source,omitempty"`
	// cache_control
	CacheControl *cacheControlHint `json:"cache_control,omitempty"`
}

type anthropicImageSource struct {
	Type      string `json:"type"` // "base64"
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthropicMessage struct {
	Role    string           `json:"role"` // "user" | "assistant"
	Content []anthropicBlock `json:"content"`
}

type anthropicTool struct {
	Name         string            `json:"name"`
	Description  string            `json:"description,omitempty"`
	InputSchema  interface{}       `json:"input_schema"`
	CacheControl *cacheControlHint `json:"cache_control,omitempty"`
}

type anthropicRequest struct {
	Model       string             `json:"model"`
	System      []anthropicBlock   `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	MaxTokens   int                `json:"max_tokens"`
	Stream      bool               `json:"stream"`
	Temperature *float64           `json:"temperature,omitempty"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
}

// BuildRequest تاریخچه‌ی داخلی (OpenAI-shaped chatMessage) را به Messages API
// تبدیل می‌کند: system جدا، tool_calls → tool_use، پیام tool → tool_result
// داخل یک پیام user، و تصویر data URL → source.base64.
func (anthropicAdapter) BuildRequest(in adapterRequest) ([]byte, error) {
	req := anthropicRequest{
		Model:     in.Model,
		MaxTokens: in.MaxTokens,
		Stream:    in.Stream,
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = anthropicDefaultMaxTokens
	}
	req.Temperature = in.Temperature

	for _, seg := range in.Messages {
		switch seg.Role {
		case "system":
			if txt := messageText(seg.Content); txt != "" {
				// بلوک system پایدار است — بهترین جای نشانه‌ی کش.
				blk := anthropicBlock{Type: "text", Text: txt}
				if in.CacheControl {
					blk.CacheControl = ephemeralCacheHint()
				}
				req.System = append(req.System, blk)
			}
		case "assistant":
			var content []anthropicBlock
			if txt := messageText(seg.Content); txt != "" {
				content = append(content, anthropicBlock{Type: "text", Text: txt})
			}
			for _, tc := range seg.ToolCalls {
				input := json.RawMessage("{}")
				if s := strings.TrimSpace(tc.Function.Arguments); s != "" && json.Valid([]byte(s)) {
					input = json.RawMessage(s)
				}
				content = append(content, anthropicBlock{
					Type: "tool_use", ID: tc.ID, Name: tc.Function.Name, Input: input,
				})
			}
			if len(content) > 0 {
				req.Messages = appendAnthropicMessage(req.Messages, "assistant", content...)
			}
		case "tool":
			blk := anthropicBlock{Type: "tool_result", ToolUseID: seg.ToolCallID, Content: messageText(seg.Content)}
			req.Messages = appendAnthropicMessage(req.Messages, "user", blk)
		default: // user
			blocks := anthropicContentBlocks(seg.Content)
			if len(blocks) > 0 {
				req.Messages = appendAnthropicMessage(req.Messages, "user", blocks...)
			}
		}
	}
	if len(in.Tools) > 0 {
		for i, t := range in.Tools {
			tool := anthropicTool{
				Name:        t.Function.Name,
				Description: t.Function.Description,
				InputSchema: t.Function.Parameters,
			}
			// نشانه‌ی کش روی آخرین ابزار: تعریف ابزارها پایدارترین بخش درخواست است.
			if in.CacheControl && i == len(in.Tools)-1 {
				tool.CacheControl = ephemeralCacheHint()
			}
			req.Tools = append(req.Tools, tool)
		}
	}
	if len(req.Messages) == 0 {
		return nil, errors.New("no messages to send")
	}
	return json.Marshal(req)
}

// appendAnthropicMessage پیام را به آخرین پیام هم‌نقش می‌چسباند؛ Messages API
// بلوک‌های tool_result را فقط داخل پیام user و پشت‌سرهم می‌پذیرد و ترتیب
// نقش‌ها باید یکتا بماند.
func appendAnthropicMessage(msgs []anthropicMessage, role string, blocks ...anthropicBlock) []anthropicMessage {
	if len(msgs) > 0 && msgs[len(msgs)-1].Role == role {
		msgs[len(msgs)-1].Content = append(msgs[len(msgs)-1].Content, blocks...)
		return msgs
	}
	return append(msgs, anthropicMessage{Role: role, Content: blocks})
}

func ephemeralCacheHint() *cacheControlHint {
	return &cacheControlHint{Type: "ephemeral"}
}

// messageText متن یک محتوای پیام را برمی‌گرداند (رشته یا بخش‌های متنی).
func messageText(content interface{}) string {
	switch v := content.(type) {
	case string:
		return v
	case []contentPart:
		var b strings.Builder
		for _, p := range v {
			if p.Type == "text" {
				b.WriteString(p.Text)
			}
		}
		return b.String()
	case []interface{}:
		var b strings.Builder
		for _, raw := range v {
			if m, ok := raw.(map[string]interface{}); ok {
				if s, ok := m["text"].(string); ok {
					b.WriteString(s)
				}
			}
		}
		return b.String()
	}
	return ""
}

// anthropicContentBlocks محتوای پیام کاربر را به بلوک‌های متنی/تصویری
// تبدیل می‌کند؛ data URL پایه۶۴ به source.base64 می‌رود.
func anthropicContentBlocks(content interface{}) []anthropicBlock {
	var out []anthropicBlock
	parts, _ := content.([]contentPart)
	if parts == nil {
		if txt := messageText(content); txt != "" {
			return []anthropicBlock{{Type: "text", Text: txt}}
		}
		return nil
	}
	for _, p := range parts {
		switch p.Type {
		case "text":
			if p.Text != "" {
				out = append(out, anthropicBlock{Type: "text", Text: p.Text})
			}
		case "image_url":
			if p.ImageURL == nil || !strings.HasPrefix(p.ImageURL.URL, "data:") {
				continue
			}
			media, data, ok := splitDataURL(p.ImageURL.URL)
			if !ok {
				continue
			}
			out = append(out, anthropicBlock{Type: "image", Source: &anthropicImageSource{Type: "base64", MediaType: media, Data: data}})
		}
	}
	return out
}

// splitDataURL یک data URL (data:image/png;base64,AAAA) را به (mediaType, data) می‌شکند.
func splitDataURL(u string) (string, string, bool) {
	rest := strings.TrimPrefix(u, "data:")
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return "", "", false
	}
	head, data := rest[:comma], rest[comma+1:]
	if !strings.HasSuffix(head, ";base64") || data == "" {
		return "", "", false
	}
	media := strings.TrimSuffix(head, ";base64")
	if media == "" {
		return "", "", false
	}
	return media, data, true
}

// ---- تجزیه‌ی استریم Messages API

type anthropicStreamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		Usage *sseUsage `json:"usage"`
	} `json:"message"`
	ContentBlock struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *sseUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// anthropicStopReason نگاشت stop_reason به finish_reason داخلی — تا منطق
// حلقه (برش‌خوردگی، دورِ ابزار کامل) بدون تغییر کار کند.
func anthropicStopReason(r string) string {
	switch r {
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	case "end_turn", "stop_sequence", "":
		return "stop"
	}
	return r
}

// Decode رویدادهای Messages API را به رویدادهای عمومی تبدیل می‌کند.
// خطاهای قالب (JSON نامعتبر) نادیده گرفته می‌شوند — مثل مسیر OpenAI — و
// خطای اعلام‌شده‌ی مدل (event: error) به streamEventModelError می‌رود.
func (anthropicAdapter) Decode(ctx context.Context, r io.Reader, onEvent func(streamEvent)) error {
	// نقشه‌ی index → (id, name) برای tool_use؛ آرگومان‌ها تکه‌تکه می‌آیند.
	type blockState struct{ id, name string }
	blocks := map[int]*blockState{}
	return scanSSEData(ctx, r, func(data string) bool {
		var ev anthropicStreamEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return false
		}
		switch ev.Type {
		case "message_start":
			if ev.Message.Usage != nil {
				onEvent(streamEvent{Kind: streamEventUsage, Usage: ev.Message.Usage})
			}
		case "content_block_start":
			if ev.ContentBlock.Type == "tool_use" {
				blocks[ev.Index] = &blockState{id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
				onEvent(streamEvent{Kind: streamEventTool, Index: ev.Index, ToolID: ev.ContentBlock.ID, ToolName: ev.ContentBlock.Name})
			}
		case "content_block_delta":
			switch ev.Delta.Type {
			case "text_delta":
				if ev.Delta.Text != "" {
					onEvent(streamEvent{Kind: streamEventContent, Text: ev.Delta.Text})
				}
			case "thinking_delta":
				if ev.Delta.Thinking != "" {
					onEvent(streamEvent{Kind: streamEventThinking, Text: ev.Delta.Thinking})
				}
			case "input_json_delta":
				st := blocks[ev.Index]
				evt := streamEvent{Kind: streamEventTool, Index: ev.Index, ToolArgs: ev.Delta.PartialJSON}
				if st != nil {
					evt.ToolID, evt.ToolName = st.id, st.name
				}
				onEvent(evt)
			}
		case "message_delta":
			if ev.Usage != nil {
				onEvent(streamEvent{Kind: streamEventUsage, Usage: ev.Usage})
			}
			if ev.Delta.StopReason != "" {
				onEvent(streamEvent{Kind: streamEventFinish, Finish: anthropicStopReason(ev.Delta.StopReason)})
			}
		case "error":
			msg := "provider stream error"
			if ev.Error != nil && ev.Error.Message != "" {
				msg = ev.Error.Message
			}
			onEvent(streamEvent{Kind: streamEventModelError, Text: msg})
			return true
		}
		return false
	})
}

// ---------------------------------------------------------------- کمکی‌ها

// fallbackEligibleStatus آیا این کد وضعیت خطای «موقت» است (مدل جایگزین
// می‌تواند ارزش یک تلاش را داشته باشد)؟ ۴xx غیر از ۴۲۹ (سهمیه) خطای درخواست
// است و با مدل دیگر هم شکست می‌خورد.
func fallbackEligibleStatus(code int) bool {
	switch code {
	case 408, 409, 425, 429, 500, 502, 503, 504, 529:
		return true
	}
	return false
}
