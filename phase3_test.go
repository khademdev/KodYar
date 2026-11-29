// فاز ۳ — کاوش قابلیت و پروتکل متنی برای مدل‌های بدون function-calling:
//
//	۱) تجزیه‌گر سخت‌گیرانه (جدول + fuzz در fuzz_test.go): بلوک نامعتبر هیچ
//	   فراخوانی‌ای نمی‌سازد، آرگومان‌ها همیشه یک آبجکت JSON است؛
//	۲) کش کاوش (سرویس‌دهنده، مدل): پیش‌فرض بومی، رد شدن tools → متنی، مدل
//	   دیگر همان سرویس دست‌نخورده؛
//	۳) سرتاسری با مدل فیلم‌نامه‌ای: یک بلوک kodyar-tool واقعاً ابزار را اجرا
//	   می‌کند (از همان مسیر اعتبارسنجی/دروازه)، نتیجه به‌صورت پیام کاربری به
//	   مدل می‌رسد، بلوک نامعتبر فقط خطا به مدل برمی‌گرداند و هیچ ابزاری اجرا
//	   نمی‌شود.
package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// ---------------------------------------------------------------- تجزیه‌گر

func TestParseTextToolCallTable(t *testing.T) {
	block := func(body string) string { return textToolBlockFence + "\n" + body + "\n```" }
	cases := []struct {
		name     string
		in       string
		wantName string
		wantArgs string
		visible  string
		errPart  string
	}{
		{name: "valid with text", in: "بررسی می‌کنم\n" + block(`{"name":"read_file","arguments":{"path":"a.go"}}`),
			wantName: "read_file", wantArgs: `{"path":"a.go"}`, visible: "بررسی می‌کنم"},
		{name: "arguments as json string", in: block(`{"name":"list_dir","arguments":"{\"path\":\".\"}"}`),
			wantName: "list_dir", wantArgs: `{"path":"."}`},
		{name: "no arguments", in: block(`{"name":"git_status"}`), wantName: "git_status", wantArgs: `{}`},
		{name: "args alias", in: block(`{"name":"git_status","args":{"porcelain":true}}`),
			wantName: "git_status", wantArgs: `{"porcelain":true}`},
		{name: "crlf", in: "```kodyar-tool\r\n{\"name\":\"list_dir\",\"arguments\":{}}\r\n```\r\n",
			wantName: "list_dir", wantArgs: `{}`},
		{name: "no block", in: "فقط یک پاسخ معمولی.", visible: "فقط یک پاسخ معمولی."},
		{name: "empty", in: "  \n\t "},
		{name: "invalid json", in: block(`{name: read_file}`), errPart: "not valid JSON"},
		{name: "missing name", in: block(`{"arguments":{}}`), errPart: `non-empty "name"`},
		{name: "empty block", in: block(""), errPart: "is empty"},
		{name: "unclosed", in: textToolBlockFence + "\n{\"name\":\"x\"}", errPart: "not closed"},
		{name: "two blocks", in: block(`{"name":"a"}`) + "\n" + block(`{"name":"b"}`), errPart: "only ONE"},
		{name: "arguments not an object", in: block(`{"name":"x","arguments":5}`), errPart: `"arguments" must be one JSON object`},
		{name: "arguments array", in: block(`{"name":"x","arguments":[1,2]}`), errPart: `"arguments" must be one JSON object`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			call, visible, err := parseTextToolCall(tc.in)
			if tc.errPart != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errPart) {
					t.Fatalf("want error containing %q, got err=%v", tc.errPart, err)
				}
				// قرارداد امنیتی: خطا هرگز فراخوانی نمی‌سازد.
				if call.Function.Name != "" || call.Function.Arguments != "" {
					t.Fatalf("a rejected block must not produce a call: %+v", call)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if call.Function.Name != tc.wantName {
				t.Fatalf("name = %q, want %q", call.Function.Name, tc.wantName)
			}
			if tc.wantName != "" && call.Type != "function" {
				t.Errorf("call type = %q, want function", call.Type)
			}
			if tc.wantArgs != "" && call.Function.Arguments != tc.wantArgs {
				t.Fatalf("arguments = %q, want %q", call.Function.Arguments, tc.wantArgs)
			}
			if tc.visible != "" && visible != tc.visible {
				t.Fatalf("visible = %q, want %q", visible, tc.visible)
			}
			if tc.wantArgs != "" {
				var m map[string]interface{}
				if e := json.Unmarshal([]byte(call.Function.Arguments), &m); e != nil {
					t.Fatalf("arguments must always be a JSON object: %v", e)
				}
			}
		})
	}
}

// ---------------------------------------------------------------- کاوش قابلیت

func TestToolProtocolProbeCache(t *testing.T) {
	old := resetToolProtocolMemoryForTest()
	t.Cleanup(func() { restoreToolProtocolMemoryForTest(old) })

	base := "https://API.Example.com/v1/"
	if got := probeToolProtocol(base, "Model-A"); got != toolProtocolNative {
		t.Fatalf("default protocol must be native, got %v", got)
	}
	noteToolProtocolRejected(base, "Model-A", "model does not support tools")
	// کلید نرمال‌شده: اسلش انتهایی آدرس و حروف مدل مهم نیستند.
	if got := probeToolProtocol("https://API.Example.com/v1", "model-a"); got != toolProtocolText {
		t.Fatalf("a rejected (provider, model) pair must be cached as text, got %v", got)
	}
	if got := probeToolProtocol(base, "Model-B"); got != toolProtocolNative {
		t.Fatalf("another model on the same provider must stay native, got %v", got)
	}
	// یک موفقیت ساده، حکم «متنی» را پاک نمی‌کند.
	noteToolProtocolNative(base, "Model-A")
	if got := probeToolProtocol(base, "Model-A"); got != toolProtocolText {
		t.Fatalf("native success must not clear a text-mode verdict, got %v", got)
	}
	if got := probeToolProtocol("https://other.example.com/v1", "Model-A"); got != toolProtocolNative {
		t.Fatalf("another provider must stay native, got %v", got)
	}
}

// ---------------------------------------------------------------- پرامپت/کاتالوگ

func TestTextToolProtocolPromptIncludesRegistryCatalog(t *testing.T) {
	defs := agentToolDefs()
	prompt := textToolProtocolPrompt(defs)
	if !strings.Contains(prompt, textToolProtocolHeader) {
		t.Fatal("prompt must carry the protocol header")
	}
	for _, want := range []string{"At most ONE", "read_file", "arguments", `{"type":"object"}`} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt is missing %q", want)
		}
	}
	// هر نام ثبت‌شده باید در کاتالوگ باشد — فهرست دستی نیست.
	for _, d := range defs {
		if !strings.Contains(prompt, d.Function.Name) {
			t.Errorf("catalog is missing registered tool %q", d.Function.Name)
		}
	}
}

func TestTextToolCatalogIsBounded(t *testing.T) {
	var many []toolDef
	for i := 0; i < 400; i++ {
		many = append(many, toolDef{Type: "function", Function: toolFunctionDef{
			Name:        fmt.Sprintf("tool_%03d", i),
			Description: strings.Repeat("x", 500),
			Parameters:  schemaObj(map[string]interface{}{"a": propStr(strings.Repeat("y", 200))}, []string{"a"}),
		}})
	}
	cat := textToolCatalog(many)
	if len(cat) > textToolCatalogMaxBytes+4096 {
		t.Fatalf("catalog must respect the size cap, got %d bytes", len(cat))
	}
	if !strings.Contains(cat, "tool_399") {
		t.Fatal("tools past the cap must still be listed by name")
	}
	if strings.Count(cat, "\n  arguments:") > 40 {
		t.Fatalf("after the cap only names should remain, got %d schemas", strings.Count(cat, "\n  arguments:"))
	}
}

func TestEnsureTextToolProtocolInjectsOnce(t *testing.T) {
	history := []chatMessage{{Role: "system", Content: "base"}}
	if !ensureTextToolProtocol(history, agentToolDefs()) {
		t.Fatal("the protocol block must be injected")
	}
	after, _ := history[0].Content.(string)
	if !strings.HasPrefix(after, "base\n\n"+textToolProtocolHeader) {
		t.Fatalf("unexpected prompt: %q", after[:min(80, len(after))])
	}
	if ensureTextToolProtocol(history, agentToolDefs()) {
		t.Fatal("a second injection must be a no-op")
	}
	if got, _ := history[0].Content.(string); got != after {
		t.Fatal("prompt must not change on the second call")
	}
}

// ---------------------------------------------------------------- تشخیص سخت‌گیرانه

// TestIsToolsUnsupportedErrorStrict پیش از هر تغییری، هر ۴۰۰ِ مرتبط با tools
// حکم «مدل ابزار ندارد» می‌گرفت؛ حالا فقط عبارت‌های صریح این حکم را می‌دهند و
// خطای شمای ابزار (درخواست ما غلط بود) هیچ حکمی نیست.
func TestIsToolsUnsupportedErrorStrict(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{name: "explicit not supported", status: 400, body: `{"error":{"message":"this model does not support tools"}}`, want: true},
		{name: "tools are not supported", status: 400, body: `{"error":{"message":"tools are not supported for this model"}}`, want: true},
		{name: "function calling disabled", status: 422, body: `{"error":{"message":"function calling is not enabled for this model"}}`, want: true},
		{name: "unknown parameter tools", status: 400, body: `{"error":{"message":"Unknown parameter: tools"}}`, want: true},
		{name: "unrecognized argument", status: 400, body: `{"error":{"message":"Unrecognized request argument supplied: tools"}}`, want: true},
		{name: "tool_choice unsupported", status: 404, body: `{"error":{"message":"tool_choice is not supported with this model"}}`, want: true},
		// شمای آرگومان/ابزار: درخواست ما غلط است، نه نبود قابلیت مدل.
		{name: "openai schema error", status: 400, body: `{"error":{"message":"Invalid schema for function 'read_file': In context=('properties', 'path'), 'type' is required."}}`},
		{name: "indexed tool schema", status: 400, body: `{"error":{"message":"tools[0].function.parameters: schema is invalid"}}`},
		{name: "anthropic input schema", status: 400, body: `{"error":{"message":"tools.0.custom.input_schema: Input should be a valid dictionary"}}`},
		{name: "missing required property", status: 400, body: `{"error":{"message":"tool call is missing required property 'path'"}}`},
		{name: "tools feature under 500", status: 500, body: `{"error":{"message":"tools are not supported"}}`},
		// عبارت صریح بر نشانه‌ی شمای ابزار اولویت دارد.
		{name: "schema phrase with explicit refusal", status: 400, body: `{"error":{"message":"tools schema is not supported by this model"}}`, want: true},
		{name: "input_schema phrase with explicit refusal", status: 400, body: `{"error":{"message":"tools[0].input_schema ignored: function calling is not supported here"}}`, want: true},
		{name: "invalid temperature", status: 400, body: `{"error":{"message":"temperature is invalid"}}`},
		{name: "no tool mention", status: 400, body: `{"error":{"message":"bad request"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isToolsUnsupportedError(tc.status, tc.body); got != tc.want {
				t.Fatalf("isToolsUnsupportedError(%d, %q) = %v, want %v", tc.status, tc.body, got, tc.want)
			}
		})
	}
}

// TestUnsupportedPhraseBeatsSchemaMarkers ترتیب تشخیص: نشانهٔ شمای ابزار
// («schema») نباید حکم صریح «پشتیبانی نمی‌شود» را خنثی کند؛ و در نبود حکم
// صریح، همان نشانه هرگز به «متنی» تبدیل نمی‌شود.
func TestUnsupportedPhraseBeatsSchemaMarkers(t *testing.T) {
	refusals := []string{
		`{"error":{"message":"tools schema is not supported by this model"}}`,
		`{"error":{"message":"tools[0].function.parameters: schema rejected because tools are not supported"}}`,
		`{"error":{"message":"invalid tool schema: function calling is not enabled for this model"}}`,
		`{"error":{"message":"unknown parameter: tools (schema is required)"}}`,
	}
	for _, body := range refusals {
		if !isToolsUnsupportedError(400, body) {
			t.Fatalf("an explicit refusal must win over schema markers: %s", body)
		}
	}
	schemaOnly := []string{
		`{"error":{"message":"tools schema is invalid: 'type' is required"}}`,
		`{"error":{"message":"tools[0].function.parameters: additional property 'x' not allowed"}}`,
	}
	for _, body := range schemaOnly {
		if isToolsUnsupportedError(400, body) {
			t.Fatalf("a schema-only error must not flip the model: %s", body)
		}
		if !toolSchemaErrorHint(body) {
			t.Fatalf("a schema-only error must still be reviewable as such: %s", body)
		}
	}
}

// TestToolProtocolReviewAndReset راه بازبینی: حکم‌ها با دلیل و زمان نمایش داده
// می‌شوند و می‌توان یک مدل/سرویس‌دهنده یا همه را پاک کرد.
func TestToolProtocolReviewAndReset(t *testing.T) {
	old := resetToolProtocolMemoryForTest()
	t.Cleanup(func() { restoreToolProtocolMemoryForTest(old) })
	env := newE2E(t)
	base, model := env.model.URL(), env.app.settings.Model

	noteToolProtocolRejected(base, model, "model does not support tools")
	state := env.app.ToolProtocolState()
	var found *ToolProtocolEntry
	for i := range state {
		if state[i].Model == strings.ToLower(model) {
			found = &state[i]
		}
	}
	if found == nil {
		t.Fatalf("the text verdict must be reviewable, state=%v", state)
	}
	if found.Mode != "text" || found.Reason == "" || found.At == 0 {
		t.Fatalf("entry must carry mode, reason and time, got %+v", *found)
	}
	if found.Provider != env.app.settings.Providers[0].ID {
		t.Fatalf("provider label = %q, want the provider id", found.Provider)
	}

	// پاک‌کردن فقط همان مدلِ همان سرویس‌دهنده.
	if err := env.app.ResetToolProtocol(env.app.settings.Providers[0].ID, model); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if got := probeToolProtocol(base, model); got != toolProtocolNative {
		t.Fatalf("after reset the pair must probe natively again, got %v", got)
	}

	noteToolProtocolRejected(base, "another-model", "x")
	if err := env.app.ResetToolProtocol("", ""); err != nil {
		t.Fatalf("reset all: %v", err)
	}
	if left := env.app.ToolProtocolState(); len(left) != 0 {
		t.Fatalf("reset all must clear every verdict, left %v", left)
	}
	if err := env.app.ResetToolProtocol("no-such-provider", ""); err == nil {
		t.Fatal("an unknown provider must be reported")
	}
}

// TestToolSchemaErrorDoesNotFlipProtocol سرتاسری: ۴۰۰ِ شمای ابزار نه همان نوبت
// به متن سوئیچ می‌کند، نه حکمی در کش می‌گذارد؛ خطا به کاربر می‌رسد.
func TestToolSchemaErrorDoesNotFlipProtocol(t *testing.T) {
	withSingleAttempt(t)
	old := resetToolProtocolMemoryForTest()
	t.Cleanup(func() { restoreToolProtocolMemoryForTest(old) })

	env := newE2E(t, scenarioStep{
		Status:     400,
		StatusBody: `{"error":{"message":"Invalid schema for function 'read_file': 'type' is required"}}`,
		ReqNote:    "tool schema 400",
	})
	env.writeFile("a.txt", "hello")

	env.send("a.txt را بخوان")

	if n := env.model.count(); n != 1 {
		t.Fatalf("a schema 400 must not be retried in text mode, got %d requests", n)
	}
	if got := probeToolProtocol(env.model.URL(), env.app.settings.Model); got != toolProtocolNative {
		t.Fatalf("a schema 400 must not cache a text verdict, got %v", got)
	}
	for _, e := range env.app.ToolProtocolState() {
		if e.Mode == "text" {
			t.Fatalf("schema error left a text verdict behind: %+v", e)
		}
	}
	if ev := env.lastEvent("chat:error"); ev == nil {
		t.Fatal("the provider error must still reach the user")
	}
}

// ---------------------------------------------------------------- سرتاسری

// textToolBlock بلوک kodyar-tool برای یک فراخوانی.
func textToolBlock(name, args string) string {
	return textToolBlockFence + "\n" + `{"name":"` + name + `","arguments":` + args + "}\n```"
}

// TestTextProtocolToolCallExecutes بلوک متنیِ معتبر از همان مسیر بومی اجرا
// می‌شود و نتیجه به‌صورت پیام کاربری به مدل می‌رسد.
func TestTextProtocolToolCallExecutes(t *testing.T) {
	withSingleAttempt(t)
	old := resetToolProtocolMemoryForTest()
	t.Cleanup(func() { restoreToolProtocolMemoryForTest(old) })

	env := newE2E(t,
		scenarioStep{Text: "بررسی می‌کنم\n" + textToolBlock("list_dir", `{"path":"."}`), ReqNote: "text tool call"},
		scenarioStep{Text: "فایل‌ها را دیدم.", ReqNote: "final"},
	)
	noteToolProtocolRejected(env.model.URL(), env.app.settings.Model, "model does not support tools")
	env.writeFile("note.txt", "hi")

	conv := env.send("چه فایلی اینجاست؟")

	reqs := env.model.requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests (tool call + final), got %d", len(reqs))
	}
	if len(reqs[0].Tools) != 0 {
		t.Fatalf("text mode must not send native tools, got %d", len(reqs[0].Tools))
	}
	sys, _ := reqs[0].Messages[0].Content.(string)
	if !strings.Contains(sys, textToolProtocolHeader) {
		t.Fatal("the text protocol instructions must be part of the system prompt")
	}
	// نتیجه‌ی ابزار در پیام کاربریِ درخواست دوم است (نه role=tool).
	var resultSeen bool
	for _, m := range reqs[1].Messages {
		s, _ := m.Content.(string)
		if strings.Contains(s, "TOOL RESULT (list_dir, ok)") && strings.Contains(s, "note.txt") {
			resultSeen = true
		}
		if m.Role == "tool" {
			t.Fatal("text mode must not send native tool messages")
		}
	}
	if !resultSeen {
		t.Fatalf("the tool result must reach the model as a user message; messages=%v", summarizeMessages(reqs[1].Messages))
	}
	// گفتگو کارت ابزار را دارد (همان شکل ذخیره‌سازی بومی).
	var toolMsg *Message
	for i := range conv.Messages {
		if conv.Messages[i].Role == "tool" {
			toolMsg = &conv.Messages[i]
		}
	}
	if toolMsg == nil || toolMsg.ToolName != "list_dir" || !toolMsg.ToolOK {
		t.Fatalf("expected a successful list_dir tool message, got %+v", toolMsg)
	}
	if got := lastAssistantText(conv); !strings.Contains(got, "فایل‌ها را دیدم") {
		t.Fatalf("final answer = %q", got)
	}
	if ev := env.lastEvent("chat:error"); ev != nil {
		t.Fatalf("text-protocol turn must not error: %+v", ev.data)
	}
	// اعلان حالت سازگار در UI.
	var notified bool
	for _, n := range env.noticesText() {
		if strings.Contains(n, "حالت سازگار") {
			notified = true
		}
	}
	if !notified {
		t.Fatalf("a compatibility-mode notice is required, notices=%v", env.noticesText())
	}
}

// TestToolsRejectionSwitchesToTextProtocol کاوش واقعی: اولین درخواست بومی است و
// سرویس‌دهنده tools را رد می‌کند؛ همان نوبت با پروتکل متنی ادامه می‌یابد، نتیجه
// در کش برای (سرویس‌دهنده، مدل) می‌ماند و ابزار اجرا می‌شود.
func TestToolsRejectionSwitchesToTextProtocol(t *testing.T) {
	withSingleAttempt(t)
	old := resetToolProtocolMemoryForTest()
	t.Cleanup(func() { restoreToolProtocolMemoryForTest(old) })

	env := newE2E(t,
		scenarioStep{Status: 400, StatusBody: `{"error":{"message":"this model does not support tools"}}`, ReqNote: "tools rejected"},
		scenarioStep{Text: "می‌خوانم\n" + textToolBlock("read_file", `{"path":"a.txt"}`), ReqNote: "text call"},
		scenarioStep{Text: "محتوا خوانده شد.", ReqNote: "final"},
	)
	env.writeFile("a.txt", "hello")

	conv := env.send("a.txt را بخوان")

	reqs := env.model.requests()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 requests (native 400, text call, final), got %d", len(reqs))
	}
	if len(reqs[0].Tools) == 0 {
		t.Fatal("the first attempt must probe with native tools")
	}
	if len(reqs[1].Tools) != 0 {
		t.Fatal("after the 400 the retry must not send native tools")
	}
	sys, _ := reqs[1].Messages[0].Content.(string)
	if !strings.Contains(sys, textToolProtocolHeader) {
		t.Fatal("the text protocol must be injected into the same turn's retry")
	}
	if got := probeToolProtocol(env.model.URL(), env.app.settings.Model); got != toolProtocolText {
		t.Fatalf("the probe result must be cached as text, got %v", got)
	}
	var executed bool
	for _, m := range conv.Messages {
		if m.Role == "tool" && m.ToolName == "read_file" && m.ToolOK {
			executed = true
		}
	}
	if !executed {
		t.Fatalf("the text-protocol call must execute after the switch, messages=%v", summarizeStored(conv.Messages))
	}
	var told bool
	for _, n := range env.noticesText() {
		if strings.Contains(n, "پشتیبانی نمی‌کند") {
			told = true
		}
	}
	if !told {
		t.Fatalf("the user must be told about the protocol switch, notices=%v", env.noticesText())
	}
	if got := lastAssistantText(conv); !strings.Contains(got, "محتوا خوانده شد") {
		t.Fatalf("final answer = %q", got)
	}
}

// TestTextProtocolInvalidBlockNeverExecutes بلوک نامعتبر: خطا به مدل برمی‌گردد،
// هیچ ابزاری اجرا نمی‌شود و نوبت با پاسخ درست ادامه می‌یابد.
func TestTextProtocolInvalidBlockNeverExecutes(t *testing.T) {
	withSingleAttempt(t)
	old := resetToolProtocolMemoryForTest()
	t.Cleanup(func() { restoreToolProtocolMemoryForTest(old) })

	env := newE2E(t,
		scenarioStep{Text: textToolBlockFence + "\n" + `{"name":"read_file","arguments":` + "\n```", ReqNote: "broken block"},
		scenarioStep{Text: "ببخشید، دوباره تلاش می‌کنم.", ReqNote: "final"},
	)
	noteToolProtocolRejected(env.model.URL(), env.app.settings.Model, "model does not support tools")
	env.writeFile("a.txt", "hello")

	conv := env.send("فایل a.txt را بخوان")

	reqs := env.model.requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	var errSeen bool
	for _, m := range reqs[1].Messages {
		s, _ := m.Content.(string)
		if strings.Contains(s, "rejected before execution") && strings.Contains(s, "Nothing was executed") {
			errSeen = true
		}
	}
	if !errSeen {
		t.Fatalf("the parse error must be returned to the model; messages=%v", summarizeMessages(reqs[1].Messages))
	}
	for _, m := range conv.Messages {
		if m.Role == "tool" {
			t.Fatalf("a rejected block must execute nothing, got tool message %+v", m)
		}
	}
	var warned bool
	for _, n := range env.noticesText() {
		if strings.Contains(n, "نامعتبر") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("the invalid block must be reported, notices=%v", env.noticesText())
	}
	if got := lastAssistantText(conv); !strings.Contains(got, "دوباره تلاش") {
		t.Fatalf("final answer = %q", got)
	}
}

// TestTextProtocolCallGoesThroughToolGuard همان دروازه‌های بومی: نوشتن ممنوع
// بیرون از پوشه رد می‌شود و نوشتن داخل پوشه انجام می‌شود.
func TestTextProtocolCallGoesThroughToolGuard(t *testing.T) {
	withSingleAttempt(t)
	old := resetToolProtocolMemoryForTest()
	t.Cleanup(func() { restoreToolProtocolMemoryForTest(old) })

	env := newE2E(t,
		scenarioStep{Text: "نوشتن\n" + textToolBlock("write_file", `{"path":"../escape.txt","content":"x"}`), ReqNote: "escape write"},
		scenarioStep{Text: "حالا داخل پوشه\n" + textToolBlock("write_file", `{"path":"made.txt","content":"ok"}`), ReqNote: "inside write"},
		scenarioStep{Text: "تمام.", ReqNote: "final"},
	)
	noteToolProtocolRejected(env.model.URL(), env.app.settings.Model, "model does not support tools")

	conv := env.send("یک فایل بساز")

	if got := env.readFile("made.txt"); got != "ok" {
		t.Fatalf("the in-workspace write must execute, got %q", got)
	}
	var sawEscape, sawInside bool
	for _, m := range conv.Messages {
		if m.Role != "tool" || m.ToolName != "write_file" {
			continue
		}
		if m.ToolArgs != "" && strings.Contains(m.ToolArgs, "escape.txt") {
			sawEscape = true
			if m.ToolOK {
				t.Error("a write escaping the workspace must be refused")
			}
		}
		if strings.Contains(m.ToolArgs, "made.txt") && m.ToolOK {
			sawInside = true
		}
	}
	if !sawEscape {
		t.Fatalf("expected the escaping write to be attempted and refused, messages=%v", summarizeStored(conv.Messages))
	}
	if !sawInside {
		t.Fatalf("expected the in-workspace write to succeed, messages=%v", summarizeStored(conv.Messages))
	}
}

// summarizeMessages خلاصه‌ی کوتاه تاریخچه برای پیام خطا (متن‌ها بریده می‌شوند).
func summarizeStored(msgs []Message) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Role+": "+snippetText(m.Content))
	}
	return out
}

// snippetText متن کوتاه و تک‌خطی برای پیام خطا.
func snippetText(s string) string {
	if r := []rune(s); len(r) > 100 {
		s = string(r[:100]) + "…"
	}
	return strings.ReplaceAll(s, "\n", " ")
}

func summarizeMessages(msgs []chatMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		s, _ := m.Content.(string)
		if r := []rune(s); len(r) > 100 {
			s = string(r[:100]) + "…"
		}
		out = append(out, m.Role+": "+snippetText(s))
	}
	return out
}
