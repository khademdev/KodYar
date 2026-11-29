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
	"strings"
	"sync"
)

// ---------------------------------------------------------------- کاوش قابلیت

// toolProtocol قالب فراخوانی ابزار برای یک (سرویس‌دهنده، مدل).
type toolProtocol int

const (
	toolProtocolNative toolProtocol = iota // tools/tool_use بومی
	toolProtocolText                       // پروتکل متنی سازگاری
)

// toolProtocolMem حافظه‌ی درون‌حافظه‌ای حالت ابزار — تا restart عمر دارد.
// کلید = کلید نرمال‌شده‌ی سرویس‌دهنده + "|" + مدل (مدل‌های مختلف یک سرویس
// قابلیت یکسان ندارند).
var toolProtocolMem struct {
	mu    sync.Mutex
	modes map[string]toolProtocol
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
	if m, ok := toolProtocolMem.modes[k]; ok {
		return m
	}
	return toolProtocolNative
}

// noteToolProtocolRejected کاوش: این سرویس‌دهنده/مدل پارامتر tools را رد کرد.
// از این پس (تا restart) پروتکل متنی استفاده می‌شود.
func noteToolProtocolRejected(baseURL, model string) {
	setToolProtocol(baseURL, model, toolProtocolText)
}

// noteToolProtocolNative کاوش: درخواست با tools بومی موفق شد.
func noteToolProtocolNative(baseURL, model string) {
	k := toolProtocolKey(baseURL, model)
	toolProtocolMem.mu.Lock()
	if toolProtocolMem.modes == nil {
		toolProtocolMem.modes = map[string]toolProtocol{}
	}
	// «متنی» هرگز با یک موفقیت ساده پاک نمی‌شود؛ فقط ثبت بومی برای جفت تازه.
	if _, ok := toolProtocolMem.modes[k]; !ok {
		toolProtocolMem.modes[k] = toolProtocolNative
	}
	toolProtocolMem.mu.Unlock()
}

func setToolProtocol(baseURL, model string, mode toolProtocol) {
	k := toolProtocolKey(baseURL, model)
	toolProtocolMem.mu.Lock()
	if toolProtocolMem.modes == nil {
		toolProtocolMem.modes = map[string]toolProtocol{}
	}
	toolProtocolMem.modes[k] = mode
	toolProtocolMem.mu.Unlock()
}

// resetToolProtocolMemoryForTest برای تست‌ها: حافظه را پاک و قبلی را برمی‌گرداند.
func resetToolProtocolMemoryForTest() map[string]toolProtocol {
	toolProtocolMem.mu.Lock()
	old := toolProtocolMem.modes
	toolProtocolMem.modes = map[string]toolProtocol{}
	toolProtocolMem.mu.Unlock()
	return old
}

// restoreToolProtocolMemoryForTest مقدار قبلی را برمی‌گرداند.
func restoreToolProtocolMemoryForTest(old map[string]toolProtocol) {
	toolProtocolMem.mu.Lock()
	toolProtocolMem.modes = old
	toolProtocolMem.mu.Unlock()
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
