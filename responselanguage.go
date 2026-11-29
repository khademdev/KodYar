// responselanguage.go — زبان پاسخ قابل‌نمایش (Settings.ResponseLanguage).
//
// قاعدهٔ «همیشه فارسی بنویس» در پرامپت قبلاً رشتهٔ ثابت بود؛ اکنون جملهٔ زبان
// از همین فایل ساخته می‌شود. پیش‌فرض «fa» است، «auto» یعنی هم‌زبان کاربر و هر
// کد ناشناخته به «fa» برمی‌گردد (fail-safe: خروجی معتبر و قابل‌خواندن).
package main

import "strings"

// responseLanguages نگاشت کد زبان → نامی که در پرامپت می‌آید. "auto" یعنی
// «همان زبان کاربر» و هر کد ناشناخته‌ای به پیش‌فرض (فارسی) برمی‌گردد.
var responseLanguages = map[string]string{
	"fa": "Persian (Farsi)", "en": "English", "ar": "Arabic", "tr": "Turkish",
	"de": "German", "fr": "French", "es": "Spanish", "ru": "Russian",
	"zh": "Chinese", "hi": "Hindi", "auto": "",
}

// normalizeResponseLanguage کد زبان را استاندارد می‌کند (خالی/ناشناخته → fa).
func normalizeResponseLanguage(code string) string {
	c := strings.ToLower(strings.TrimSpace(code))
	if _, ok := responseLanguages[c]; ok {
		return c
	}
	return "fa"
}

// responseLanguageName نام انگلیسی زبان برای جمله‌ی پرامپت.
func responseLanguageName(code string) string {
	return responseLanguages[normalizeResponseLanguage(code)]
}

// responseRule جمله‌ی قاعده‌ی زبان پاسخ را می‌سازد — جای رشته‌ی ثابت «همیشه
// فارسی بنویس».
func responseRule(code string) string {
	c := normalizeResponseLanguage(code)
	if c == "auto" {
		return "ALWAYS write your visible answers to the user in the same language the user writes in, concise, friendly and structured with Markdown.\n"
	}
	return "ALWAYS write your visible answers to the user in " + responseLanguages[c] + " (" + c + "), concise, friendly and structured with Markdown.\n"
}

// languageName نام زبانی که مدل باید پاسخ دهد (برای جمله‌های پرامپت).
func (st promptRuntimeState) languageName() string {
	if normalizeResponseLanguage(st.ResponseLanguage) == "auto" {
		return "the user's language"
	}
	return responseLanguages[normalizeResponseLanguage(st.ResponseLanguage)]
}

// SetResponseLanguage زبان پاسخ قابل‌نمایش را ذخیره می‌کند؛ مقدار خالی یا
// ناشناخته به پیش‌فرض «fa» برمی‌گردد (fail-safe: خروجی معتبر و قابل‌خواندن).
func (a *App) SetResponseLanguage(lang string) error {
	defer a.recoverBound("SetResponseLanguage")
	code := normalizeResponseLanguage(lang)
	a.mu.Lock()
	a.settings.ResponseLanguage = code
	err := a.saveSettings()
	a.mu.Unlock()
	return err
}
