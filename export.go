// export.go — خروجی گرفتن از یک گفتگو (Markdown / JSON) با پاک‌سازی رازها.
//
// چرا scrubSecrets: متن گفتگو ممکن است آرگومان‌های ابزار، خروجی دستور یا
// محتوای فایل حساس را داشته باشد؛ همان پاک‌سازی بسته‌ی تشخیصی
// (diagnostics.go) روی خروجی هم اعمال می‌شود. تصاویر (data URL پایه۶۴) در
// خروجی نمی‌آیند — فقط تعدادشان ذکر می‌شود — تا فایل خروجی کوچک و قابل‌اشتراک
// بماند.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// exportMessage تصویرها را برای خروجی حذف می‌کند و جای آن‌ها نشانه می‌گذارد.
func exportMessage(m Message) Message {
	if n := len(m.Images); n > 0 {
		m.Content += fmt.Sprintf("\n\n[%d image(s) omitted from the export]", n)
		m.Images = nil
	}
	return m
}

// exportMarkdown گفتگو را به Markdown خوانا تبدیل می‌کند.
func exportMarkdown(conv *Conversation) string {
	var b strings.Builder
	title := strings.TrimSpace(conv.Title)
	if title == "" {
		title = "KodYar conversation"
	}
	b.WriteString("# " + title + "\n\n")
	fmt.Fprintf(&b, "- exported: %s\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(&b, "- conversation: `%s`\n", conv.ID)
	if conv.CreatedAt > 0 {
		fmt.Fprintf(&b, "- created: %s\n", time.Unix(conv.CreatedAt, 0).Format(time.RFC3339))
	}
	if conv.UpdatedAt > 0 {
		fmt.Fprintf(&b, "- updated: %s\n", time.Unix(conv.UpdatedAt, 0).Format(time.RFC3339))
	}
	b.WriteString("\n")
	for _, raw := range conv.Messages {
		m := exportMessage(raw)
		switch m.Role {
		case "user":
			b.WriteString("## User\n\n")
		case "assistant":
			b.WriteString("## Assistant\n\n")
		case "tool":
			status := "ok"
			if !m.ToolOK {
				status = "error"
			}
			fmt.Fprintf(&b, "### Tool: %s (%s, %dms)\n\n", m.ToolName, status, m.ToolMs)
		default:
			fmt.Fprintf(&b, "## %s\n\n", m.Role)
		}
		if m.Role == "tool" && strings.TrimSpace(m.ToolArgs) != "" {
			b.WriteString("Arguments:\n\n```json\n" + strings.TrimSpace(m.ToolArgs) + "\n```\n\n")
		}
		if txt := strings.TrimSpace(m.Content); txt != "" {
			if m.Role == "tool" {
				b.WriteString("```\n" + txt + "\n```\n\n")
			} else {
				b.WriteString(txt + "\n\n")
			}
		}
		if m.Aborted {
			b.WriteString("_aborted by the user_\n\n")
		}
		if m.Unfinished {
			b.WriteString("_unfinished (round budget reached)_\n\n")
		}
	}
	return b.String()
}

// exportJSON خروجی ساختارمند (بدون تصویرها) می‌سازد.
func exportJSON(conv *Conversation) (string, error) {
	type exportDoc struct {
		ExportedAt   string       `json:"exportedAt"`
		Conversation Conversation `json:"conversation"`
	}
	cp := *conv
	msgs := make([]Message, len(cp.Messages))
	for i, m := range cp.Messages {
		msgs[i] = exportMessage(m)
	}
	cp.Messages = msgs
	raw, err := json.MarshalIndent(exportDoc{ExportedAt: time.Now().Format(time.RFC3339), Conversation: cp}, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

// ExportConversation متن کامل یک گفتگو را برمی‌گرداند (format: markdown|json).
// همه‌ی متن با scrubSecrets پاک می‌شود؛ هیچ فایلی روی دیسک نوشته نمی‌شود.
func (a *App) ExportConversation(id, format string) (string, error) {
	defer a.recoverBound("ExportConversation")
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("شناسه‌ی گفتگو لازم است")
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "markdown", "md":
		format = "markdown"
	case "json":
		format = "json"
	default:
		return "", errors.New("قالب خروجی پشتیبانی نمی‌شود؛ markdown یا json")
	}

	a.mu.Lock()
	conv, err := a.loadConversation(id)
	a.mu.Unlock()
	if err != nil {
		return "", err
	}
	if conv == nil {
		return "", errors.New("گفتگو پیدا نشد")
	}

	var out string
	if format == "json" {
		out, err = exportJSON(conv)
		if err != nil {
			return "", err
		}
	} else {
		out = exportMarkdown(conv)
	}
	return scrubSecrets(out), nil
}
