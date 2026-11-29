// toolprotocol.go — فاز ۳: کاوش قابلیت + پروتکل متنی برای مدل‌هایی که
// فراخوانی بومی تابع (tools / tool_use) را پشتیبانی نمی‌کنند.
//
// دو بخش دارد:
//
//	۱) کاوش قابلیت (probeToolProtocol): حالت هر جفت (سرویس‌دهنده، مدل) در حافظه
//	   کش می‌شود. اولین درخواست همیشه بومی است؛ اگر سرویس‌دهنده پارامتر tools را
//	   با ۴۰۰ رد کند (همان تشخیص isToolsUnsupportedError)، آن جفت برای همیشه
//	   «متنی» علامت می‌خورد و همان نوبت با پروتکل متنی ادامه می‌یابد. یک پاسخ
//	   موفق با tools بومی، جفت را «بومی» تثبیت می‌کند.
//
//	۲) پروتکل متنی سخت‌گیرانه: مدل باید در هر پیام حداکثر یک بلوک
//
//	   ```kodyar-tool
//	   {"name":"read_file","arguments":{"path":"a.go"}}
//	   ```
//
//	   بفرستد. تجزیه‌ی خراب هیچ ابزاری اجرا نمی‌کند؛ خطا به‌صورت پیام انگلیسی
//	   به مدل برمی‌گردد. فراخوانیِ پارس‌شده از همان مسیر فراخوانی بومی می‌رود:
//	   parseToolArgs/validateToolArgs، دروازه‌ی دسترسی، مودال Diff و محافظ
//	   حلقه‌ی تکرار — هیچ مسیر میان‌بری وجود ندارد.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------- کاوش قابلیت

// toolProtocol قالب فراخوانی ابزار برای یک (سرویس‌دهنده، مدل).
type toolProtocol int

const (
	toolProtocolNative toolProtocol = iota // tools/tool_use بومی
	toolProtocolText                       // پروتکل متنی سازگاری
)

// toolProtocolRecord یک حکم کاوش همراه با دلیلش — دلیل برای بازبینی کاربر
// (ToolProtocolState) و لاگ ذخیره می‌شود؛ بدون آن معلوم نیست مدل چرا متنی شد.
type toolProtocolRecord struct {
	mode   toolProtocol
	reason string
	at     int64
}

// toolProtocolMem حافظه‌ی درون‌حافظه‌ای حالت ابزار — تا restart (یا
// ResetToolProtocol) عمر دارد. کلید = کلید نرمال‌شده‌ی سرویس‌دهنده + "|" + مدل
// (مدل‌های مختلف یک سرویس قابلیت یکسان ندارند).
var toolProtocolMem struct {
	mu    sync.Mutex
	modes map[string]toolProtocolRecord
}

// toolProtocolKey کلید کش برای (سرویس‌دهنده، مدل).
func toolProtocolKey(baseURL, model string) string {
	return streamUsageProviderKey(baseURL) + "|" + strings.ToLower(strings.TrimSpace(model))
}

// probeToolProtocol حالت کش‌شده را برمی‌گرداند (پیش‌فرض: بومی).
func probeToolProtocol(baseURL, model string) toolProtocol {
	k := toolProtocolKey(baseURL, model)
	toolProtocolMem.mu.Lock()
	defer toolProtocolMem.mu.Unlock()
	if rec, ok := toolProtocolMem.modes[k]; ok {
		return rec.mode
	}
	return toolProtocolNative
}

// noteToolProtocolRejected کاوش: این سرویس‌دهنده/مدل پارامتر tools را رد کرد.
// از این پس (تا restart/بازبینی) پروتکل متنی استفاده می‌شود. reason متن خطای
// سرویس‌دهنده است تا بعداً بتوان تصمیم کش را بازبینی کرد.
func noteToolProtocolRejected(baseURL, model, reason string) {
	setToolProtocol(baseURL, model, toolProtocolRecord{
		mode:   toolProtocolText,
		reason: strings.TrimSpace(reason),
		at:     time.Now().Unix(),
	})
}

// noteToolProtocolNative کاوش: درخواست با tools بومی موفق شد.
func noteToolProtocolNative(baseURL, model string) {
	k := toolProtocolKey(baseURL, model)
	toolProtocolMem.mu.Lock()
	if toolProtocolMem.modes == nil {
		toolProtocolMem.modes = map[string]toolProtocolRecord{}
	}
	// «متنی» هرگز با یک موفقیت ساده پاک نمی‌شود؛ فقط ثبت بومی برای جفت تازه.
	if _, ok := toolProtocolMem.modes[k]; !ok {
		toolProtocolMem.modes[k] = toolProtocolRecord{mode: toolProtocolNative, at: time.Now().Unix()}
	}
	toolProtocolMem.mu.Unlock()
}

func setToolProtocol(baseURL, model string, rec toolProtocolRecord) {
	k := toolProtocolKey(baseURL, model)
	toolProtocolMem.mu.Lock()
	if toolProtocolMem.modes == nil {
		toolProtocolMem.modes = map[string]toolProtocolRecord{}
	}
	toolProtocolMem.modes[k] = rec
	toolProtocolMem.mu.Unlock()
}

// resetToolProtocolMemoryForTest برای تست‌ها: حافظه را پاک و قبلی را برمی‌گرداند.
func resetToolProtocolMemoryForTest() map[string]toolProtocolRecord {
	toolProtocolMem.mu.Lock()
	old := toolProtocolMem.modes
	toolProtocolMem.modes = map[string]toolProtocolRecord{}
	toolProtocolMem.mu.Unlock()
	return old
}

// restoreToolProtocolMemoryForTest مقدار قبلی را برمی‌گرداند.
func restoreToolProtocolMemoryForTest(old map[string]toolProtocolRecord) {
	toolProtocolMem.mu.Lock()
	toolProtocolMem.modes = old
	toolProtocolMem.mu.Unlock()
}

// ---------------------------------------------------------------- بازبینی

// ToolProtocolEntry یک حکم کش‌شده‌ی کاوش ابزار برای نمایش/بازبینی.
type ToolProtocolEntry struct {
	// Provider شناسه‌ی Provider است؛ اگر تنظیمات دیگر آن آدرس را نداشته باشد،
	// خود baseURL نرمال‌شده می‌آید.
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Mode یکی از "native" یا "text" است.
	Mode string `json:"mode"`
	// Reason متن خطای سرویس‌دهنده که باعث حکم «متنی» شد.
	Reason string `json:"reason,omitempty"`
	At     int64  `json:"at,omitempty"`
}

// ToolProtocolState برای بازبینی: هر حکم کش‌شده‌ی (سرویس‌دهنده، مدل) با دلیل.
// ترتیب پایدار (سرویس‌دهنده سپس مدل) تا خروجی قابل‌مقایسه باشد.
func (a *App) ToolProtocolState() []ToolProtocolEntry {
	defer a.recoverBound("ToolProtocolState")

	type kv struct {
		key string
		rec toolProtocolRecord
	}
	toolProtocolMem.mu.Lock()
	rows := make([]kv, 0, len(toolProtocolMem.modes))
	for k, rec := range toolProtocolMem.modes {
		rows = append(rows, kv{key: k, rec: rec})
	}
	toolProtocolMem.mu.Unlock()

	labels := map[string]string{}
	a.mu.Lock()
	for _, p := range a.settings.Providers {
		if p.ID == "" || p.BaseURL == "" {
			continue
		}
		labels[streamUsageProviderKey(p.BaseURL)] = p.ID
	}
	a.mu.Unlock()

	out := make([]ToolProtocolEntry, 0, len(rows))
	for _, r := range rows {
		base, model, _ := strings.Cut(r.key, "|")
		label := base
		if id, ok := labels[base]; ok {
			label = id
		}
		mode := "native"
		if r.rec.mode == toolProtocolText {
			mode = "text"
		}
		out = append(out, ToolProtocolEntry{
			Provider: label, Model: model, Mode: mode, Reason: r.rec.reason, At: r.rec.at,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// ResetToolProtocol حکم‌های کش‌شده را پاک می‌کند تا کاوش از نو انجام شود
// (مثلاً بعد از ارتقای مدل یا رفع مشکل شمای ابزار). providerID خالی = همه‌ی
// سرویس‌دهنده‌ها، model خالی = همه‌ی مدل‌های آن سرویس‌دهنده.
func (a *App) ResetToolProtocol(providerID, model string) error {
	defer a.recoverBound("ResetToolProtocol")
	providerID = strings.TrimSpace(providerID)
	model = strings.ToLower(strings.TrimSpace(model))
	base := ""
	if providerID != "" {
		a.mu.Lock()
		if p := a.findProvider(providerID); p != nil && p.BaseURL != "" {
			base = streamUsageProviderKey(p.BaseURL)
		}
		a.mu.Unlock()
		if base == "" {
			return errors.New("Provider «" + providerID + "» پیدا نشد")
		}
	}
	toolProtocolMem.mu.Lock()
	defer toolProtocolMem.mu.Unlock()
	for k := range toolProtocolMem.modes {
		keyBase, keyModel, _ := strings.Cut(k, "|")
		if base != "" && keyBase != base {
			continue
		}
		if model != "" && keyModel != model {
			continue
		}
		delete(toolProtocolMem.modes, k)
	}
	return nil
}

// ---------------------------------------------------------------- تشخیص سخت‌گیرانه

// toolsUnsupportedPhrases عبارت‌هایی که صریحاً می‌گویند «این مدل/سرویس‌دهنده
// ابزار نمی‌فهمد». هر پیام دیگری — هرقدر هم به tools اشاره کند — حکم قابلیت
// نیست (مثلاً ۴۰۰ِ شمای آرگومان‌ها یعنی درخواست ما غلط بود، نه نبود قابلیت).
var toolsUnsupportedPhrases = []string{
	"does not support tool", "doesn't support tool",
	"tools are not supported", "tools is not supported", "tool is not supported",
	"tool calling is not supported", "tool calling isn't supported", "tool calling not supported",
	"tool use is not supported", "tool use isn't supported", "tool use not supported",
	"function calling is not supported", "function calling isn't supported",
	"function calling is not enabled", "function calling not enabled",
	"function calling not supported", "function_call is not supported",
	"no support for tool", "no support for function calling",
	"unsupported parameter: tools", "unsupported parameter \"tools\"", "unsupported parameter 'tools'",
	"unknown parameter: tools", "unknown parameter \"tools\"", "unknown parameter 'tools'",
	"unrecognized request argument",
	"not supported for this model", "not supported with this model", "not supported by this model",
	"model does not support",
}

// toolSchemaMarkers نشانه‌ی «شمای درخواستیِ ابزار مشکل دارد». این فقط یک نشانه
// است، نه حکم: اگر همان پیام عبارت صریح نبود قابلیت داشته باشد
// («tools schema is not supported by this model»)، اولویت با حکم است.
var toolSchemaMarkers = []string{
	"schema", "input_schema", "function.parameters", "additional propert",
	"is required", "must be", "not a valid json", "invalid tool", "invalid argument",
}

// isToolsUnsupportedError فقط وقتی درست است که سرویس‌دهنده صریحاً بگوید ابزار
// پشتیبانی نمی‌شود. ترتیب مهم است: اول عبارت صریح بررسی می‌شود و همان حکم را
// می‌دهد؛ نشانه‌های شمای ابزار تنها وقتی مانع می‌شوند که عبارت صریحی در کار
// نباشد (۴۰۰ِ خالصِ شمای آرگومان‌ها یعنی درخواست ما غلط بود، نه نبود قابلیت).
func isToolsUnsupportedError(status int, body string) bool {
	if status != http.StatusBadRequest && status != http.StatusNotFound && status != http.StatusUnprocessableEntity {
		return false
	}
	b := strings.ToLower(body)
	if containsAnyPhrase(b, toolsUnsupportedPhrases) {
		return true
	}
	return false
}

// toolSchemaErrorHint آیا خطا (بدون حکم قابلیت) به شمای آرگومان‌ها/ابزار اشاره
// دارد؟ فقط برای دسته‌بندی لاگ بازبینی، نه برای تغییر حالت مدل.
func toolSchemaErrorHint(body string) bool {
	return containsAnyPhrase(strings.ToLower(body), toolSchemaMarkers)
}

// looksLikeToolRequestError تشخیص شل برای لاگ بازبینی: خطای ۴۰۰/۴۰۴/۴۲۲ که به
// ابزار اشاره دارد ولی حکم قابلیت نیست (مثلاً شمای خراب) — فقط برای ثبت دلیل.
func looksLikeToolRequestError(status int, body string) bool {
	if status != http.StatusBadRequest && status != http.StatusNotFound && status != http.StatusUnprocessableEntity {
		return false
	}
	b := strings.ToLower(body)
	for _, k := range []string{"tools", "tool_calls", "tool_choice", "tool use", "tool calling", "function calling", "function_call"} {
		if strings.Contains(b, k) {
			return true
		}
	}
	return false
}

func containsAnyPhrase(haystack string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- پروتکل متنی

const (
	// textToolBlockFence ابتدای خط بلوک ابزار (حروف کوچک مقایسه می‌شود).
	textToolBlockFence = "```kodyar-tool"
	// textToolProtocolHeader نشانه‌ی حضور بلوک دستورالعمل در پرامپت سیستمی؛
	// برای جلوگیری از تزریق دوباره‌ی آن در همان نوبت.
	textToolProtocolHeader = "TOOL PROTOCOL (compatibility mode)"
	// textToolBlockMaxBytes سقف حجم یک بلوک ابزار (جلوگیری از حافظه‌ی بیهوده).
	textToolBlockMaxBytes = 256 * 1024
	// textToolCatalogMaxBytes سقف حجم فهرست ابزارها در پرامپت؛ بیشتر از آن،
	// فقط نام‌ها می‌آیند.
	textToolCatalogMaxBytes = 24 * 1024
	// maxTextToolParseErrors حداکثر تلاش نامعتبر پیش از پایان نوبت با خطای فارسی.
	maxTextToolParseErrors = 3
)

// textToolProtocolPrompt بلوک دستورالعمل پروتکل + فهرست فشرده‌ی ابزارها با
// شمای آرگومان‌ها. متن انگلیسی است (رو به مدل).
func textToolProtocolPrompt(tools []toolDef) string {
	var b strings.Builder
	b.WriteString(textToolProtocolHeader + ":\n")
	b.WriteString("This model has no native function calling, so tools are called with a text block.\n")
	b.WriteString("To call a tool, output EXACTLY ONE fenced block like this (and nothing else in that message):\n")
	b.WriteString(textToolBlockFence + "\n")
	b.WriteString(`{"name":"read_file","arguments":{"path":"README.md"}}` + "\n")
	b.WriteString("```\n")
	b.WriteString("Rules:\n")
	b.WriteString("- At most ONE kodyar-tool block per message. Wait for the tool result before the next call.\n")
	b.WriteString("- \"arguments\" must be one JSON object that matches the tool's schema below; use {} when the tool takes no arguments.\n")
	b.WriteString("- Use only the tools listed below. There is no native tool call, so never emit a bare function call.\n")
	b.WriteString("- If the block is malformed nothing is executed and you will receive an error message: fix it and try again.\n")
	b.WriteString("- When no tool is needed, answer the user normally without any kodyar-tool block.\n")
	b.WriteString("\nTools:\n")
	b.WriteString(textToolCatalog(tools))
	return b.String()
}

// textToolCatalog فهرست فشرده‌ی ابزارها: نام + توضیح کوتاه + شمای آرگومان.
// از سقف حجم گذشتن → بقیه فقط با نام می‌آیند (مدل می‌تواند با {} صدا بزند).
func textToolCatalog(tools []toolDef) string {
	var b strings.Builder
	namesOnly := false
	for _, t := range tools {
		name := t.Function.Name
		if name == "" {
			continue
		}
		if namesOnly {
			b.WriteString("- " + name + "\n")
			continue
		}
		desc := strings.TrimSpace(t.Function.Description)
		if r := []rune(desc); len(r) > 300 {
			desc = string(r[:300]) + "…"
		}
		schema, err := json.Marshal(t.Function.Parameters)
		if err != nil || len(schema) > 1024 {
			schema = []byte(`{"type":"object"}`)
		}
		entry := "- " + name + ": " + desc + "\n  arguments: " + string(schema) + "\n"
		if b.Len()+len(entry) > textToolCatalogMaxBytes {
			namesOnly = true
			b.WriteString("- " + name + "\n")
			continue
		}
		b.WriteString(entry)
	}
	return b.String()
}

// textToolResultEnvelope نتیجه‌ی ابزار را برای مدلِ متنی می‌سازد. در این حالت
// پیام tool بومی نداریم، پس نتیجه در یک پیام کاربری می‌نشیند.
func textToolResultEnvelope(name string, ok bool, result string) string {
	status := "ok"
	if !ok {
		status = "error"
	}
	var b strings.Builder
	b.WriteString("TOOL RESULT (" + name + ", " + status + "):\n")
	b.WriteString(strings.TrimRight(result, "\n"))
	b.WriteString("\n\nDecide the next step: call another tool with one kodyar-tool block, or answer the user without one.")
	return b.String()
}

// textToolProtocolErrorText خطای تجزیه را برای مدل توضیح می‌دهد؛ هیچ ابزاری
// اجرا نشده است.
func textToolProtocolErrorText(err error) string {
	return "ERROR: your tool call block was rejected before execution: " + err.Error() + "\n" +
		"Nothing was executed. Reply with exactly one valid block:\n" +
		textToolBlockFence + "\n" +
		`{"name":"<tool>","arguments":{...}}` + "\n" +
		"```\n" +
		"...or answer the user without a tool block."
}

// ensureTextToolProtocol اگر بلوک دستورالعمل در پرامپت سیستمی نباشد، آن را
// (یک‌بار در نوبت) اضافه می‌کند و true برمی‌گرداند. برای نوبتی که وسط کار از
// مسیر بومی به متن سوئیچ می‌کند لازم است (پرامپت اولیه چنین بلوکی نداشت).
func ensureTextToolProtocol(history []chatMessage, tools []toolDef) bool {
	if len(history) == 0 || history[0].Role != "system" {
		return false
	}
	cur, ok := history[0].Content.(string)
	if !ok || strings.Contains(cur, textToolProtocolHeader) {
		return false
	}
	history[0].Content = strings.TrimRight(cur, "\n") + "\n\n" + textToolProtocolPrompt(tools)
	return true
}

// parseTextToolCall تنها بلوک kodyar-tool پیام را می‌خواند.
//
// خروجی: (فراخوانی, متن قابل‌نمایش, خطا). خطای غیرnil یعنی بلوک وجود دارد ولی
// معتبر نیست → هیچ ابزاری نباید اجرا شود. نبود بلوک خطا نیست (call خالی).
func parseTextToolCall(text string) (apiToolCall, string, error) {
	var call apiToolCall
	if strings.TrimSpace(text) == "" {
		return call, "", nil
	}
	lines := strings.Split(text, "\n")
	var payload strings.Builder
	var visible []string
	inBlock := false
	blocks := 0
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if !inBlock && strings.HasPrefix(strings.ToLower(trimmed), textToolBlockFence) {
			blocks++
			if blocks > 1 {
				return call, strings.TrimSpace(strings.Join(visible, "\n")), errors.New("only ONE kodyar-tool block is allowed per message; send one call and wait for its result")
			}
			inBlock = true
			continue
		}
		if inBlock {
			if trimmed == "```" {
				inBlock = false
				continue
			}
			if payload.Len()+len(ln) > textToolBlockMaxBytes {
				return call, "", fmt.Errorf("the tool block is larger than %d bytes; send a smaller call", textToolBlockMaxBytes)
			}
			payload.WriteString(ln)
			payload.WriteString("\n")
			continue
		}
		visible = append(visible, ln)
	}
	shown := strings.TrimSpace(strings.Join(visible, "\n"))
	if inBlock {
		return call, shown, errors.New("the kodyar-tool block is not closed with a ``` line")
	}
	if blocks == 0 {
		return call, strings.TrimSpace(text), nil
	}

	raw := strings.TrimSpace(payload.String())
	if raw == "" {
		return call, shown, errors.New("the kodyar-tool block is empty; expected JSON like {\"name\":\"read_file\",\"arguments\":{\"path\":\"a.go\"}}")
	}
	var shape struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Args      json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal([]byte(raw), &shape); err != nil {
		return call, shown, fmt.Errorf("the tool block is not valid JSON: %v (received: %s)", err, argsExcerpt(raw))
	}
	name := strings.TrimSpace(shape.Name)
	if name == "" {
		return call, shown, errors.New(`the tool block needs a non-empty "name" field`)
	}
	args := shape.Arguments
	if len(args) == 0 || string(args) == "null" {
		args = shape.Args
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	normalized, err := normalizeTextToolArgs(args)
	if err != nil {
		return call, shown, err
	}
	call.Type = "function"
	call.Function.Name = name
	call.Function.Arguments = normalized
	return call, shown, nil
}

// normalizeTextToolArgs آرگومان‌ها را به یک آبجکت JSON نرمال می‌کند:
// آبجکت مستقیم، یا رشته‌ای که خودش آبجکت JSON است (بعضی مدل‌ها آرگومان‌ها را
// رشته می‌فرستند). هر چیز دیگری خطاست — هیچ تلاشی برای «حدس» انجام نمی‌شود.
func normalizeTextToolArgs(raw json.RawMessage) (string, error) {
	var asMap map[string]interface{}
	if err := json.Unmarshal(raw, &asMap); err == nil && asMap != nil {
		out, _ := json.Marshal(asMap)
		return string(out), nil
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(asString), &m); err == nil && m != nil {
			out, _ := json.Marshal(m)
			return string(out), nil
		}
	}
	return "", errors.New(`"arguments" must be one JSON object like {"path":"a.go"} (or a string containing such an object)`)
}
