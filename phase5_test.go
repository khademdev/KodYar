// تست‌های ویژگی‌های محصول (فاز ۵): خروجی گرفتن از گفتگو با پاک‌سازی رازها و
// زبان پاسخ قابل‌تنظیم (جای قاعده‌ی ثابت فارسی در پرامپت).
package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestExportConversationMarkdownAndJSON خروجی هر دو قالب، پاک‌سازی رازها،
// حذف داده‌ی تصویر و خطاهای ورودی.
func TestExportConversationMarkdownAndJSON(t *testing.T) {
	a := newTestApp(t)
	conv := &Conversation{
		ID:        "export-demo",
		Title:     "Demo conversation",
		CreatedAt: 1700000000,
		UpdatedAt: 1700000100,
		Messages: []Message{
			{Role: "user", Content: "please use key sk-abcdef1234567890 now"},
			{Role: "assistant", Content: "done", Thinking: "reasoning"},
			{Role: "tool", ToolName: "read_file", ToolOK: true, ToolMs: 12, ToolArgs: `{"path":"a.go"}`, Content: "package main"},
			{Role: "tool", ToolName: "run_command", ToolOK: false, ToolMs: 3, Content: "boom"},
			{Role: "user", Content: "look", Images: []string{"data:image/png;base64,QUJD"}},
			{Role: "assistant", Content: "partial", Aborted: true},
		},
	}
	a.mu.Lock()
	err := a.saveConversation(conv)
	a.mu.Unlock()
	if err != nil {
		t.Fatalf("save conversation: %v", err)
	}

	md, err := a.ExportConversation("export-demo", "markdown")
	if err != nil {
		t.Fatalf("markdown export: %v", err)
	}
	for _, want := range []string{
		"# Demo conversation",
		"## User",
		"please use key",
		"### Tool: read_file (ok, 12ms)",
		"### Tool: run_command (error, 3ms)",
		"```json",
		`{"path":"a.go"}`,
		"[1 image(s) omitted from the export]",
		"_aborted by the user_",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown export missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "sk-abcdef1234567890") {
		t.Error("markdown export must scrub API-key-like secrets")
	}
	if !strings.Contains(md, "[redacted]") {
		t.Error("scrubbed secret must be replaced with [redacted]")
	}
	if strings.Contains(md, "data:image/png") {
		t.Error("image data URLs must not be exported")
	}

	raw, err := a.ExportConversation("export-demo", "json")
	if err != nil {
		t.Fatalf("json export: %v", err)
	}
	if strings.Contains(raw, "data:image/png") || strings.Contains(raw, "sk-abcdef1234567890") {
		t.Error("json export must not leak images or secrets")
	}
	var doc struct {
		ExportedAt   string `json:"exportedAt"`
		Conversation struct {
			ID       string    `json:"id"`
			Messages []Message `json:"messages"`
		} `json:"conversation"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("json export is not valid JSON: %v\n%s", err, raw)
	}
	if doc.Conversation.ID != "export-demo" || len(doc.Conversation.Messages) != 6 {
		t.Fatalf("json export content wrong: %+v", doc)
	}
	if doc.ExportedAt == "" {
		t.Error("json export must carry exportedAt")
	}
	if len(doc.Conversation.Messages[4].Images) != 0 {
		t.Error("json export must strip image data")
	}

	if _, err := a.ExportConversation("export-demo", "pdf"); err == nil {
		t.Error("unsupported format must be rejected")
	}
	if _, err := a.ExportConversation("", "json"); err == nil {
		t.Error("empty id must be rejected")
	}
	if _, err := a.ExportConversation("does-not-exist", "json"); err == nil {
		t.Error("unknown conversation must be rejected")
	}
}

// TestResponseLanguageRuleAndSetting قاعده‌ی زبان پرامپت از تنظیمات می‌آید،
// نه از رشته‌ی ثابت فارسی؛ مقدار ناشناخته fail-safe به fa برمی‌گردد.
func TestResponseLanguageRuleAndSetting(t *testing.T) {
	a := newTestApp(t)

	a.mu.Lock()
	prompt := a.agentSystemPromptForSettingsLocked("/ws")
	a.mu.Unlock()
	if !strings.Contains(prompt, "in Persian (Farsi) (fa)") {
		t.Errorf("default response language must be Persian:\n%.600s", prompt)
	}

	if err := a.SetResponseLanguage("en"); err != nil {
		t.Fatalf("SetResponseLanguage: %v", err)
	}
	a.mu.Lock()
	prompt = a.agentSystemPromptForSettingsLocked("/ws")
	stored := a.settings.ResponseLanguage
	a.mu.Unlock()
	if stored != "en" {
		t.Fatalf("stored language = %q, want en", stored)
	}
	if !strings.Contains(prompt, "in English (en)") {
		t.Errorf("prompt must ask for English when configured:\n%.600s", prompt)
	}
	if strings.Contains(prompt, "Persian") {
		t.Error("prompt must not keep the hard-coded Persian rule once another language is set")
	}

	if err := a.SetResponseLanguage("auto"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	prompt = a.agentSystemPromptForSettingsLocked("/ws")
	a.mu.Unlock()
	if !strings.Contains(prompt, "same language the user writes in") {
		t.Error("auto language must mirror the user's language")
	}

	if err := a.SetResponseLanguage("klingon"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	stored = a.settings.ResponseLanguage
	a.mu.Unlock()
	if stored != "fa" {
		t.Fatalf("unknown language must fall back to fa, got %q", stored)
	}
	if got := responseLanguageName("EN"); got != "English" {
		t.Fatalf("responseLanguageName must normalize case, got %q", got)
	}
}
