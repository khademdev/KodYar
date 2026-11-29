// تست یکپارچهٔ «مدل جایگزین» (Provider.FallbackModel) روی حلقهٔ واقعی
// streamChat با سرور httptest:
//
//	۱) خطای موقت سرویس‌دهنده (۵۰۳ پس از پایان تلاش‌های اتصال) → همان درخواست
//	   یک‌بار با مدل جایگزین تکرار می‌شود، پاسخ ذخیره می‌شود و یک اعلان فارسی
//	   می‌آید؛
//	۲) بدون مدل جایگزین همان خطا با پیام فارسی به کاربر می‌رسد و هیچ درخواست
//	   دومی فرستاده نمی‌شود؛
//	۳) خطای غیرموقت (۴۰۰) هرگز مدل را عوض نمی‌کند — حتی با مدل جایگزین تنظیم‌شده.
//
// تلاش‌های اتصال با retryMaxAttempts=1 خنثی می‌شوند تا تست بی‌درنگ باشد؛ این
// همان حالتی است که در عمل پس از پایان تلاش‌ها رخ می‌دهد.
package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// withSingleAttempt تنظیمات تلاش مجدد را برای طول تست به یک تلاش محدود می‌کند.
func withSingleAttempt(t *testing.T) {
	t.Helper()
	oldMax, oldSleep := retryMaxAttempts, retrySleepFn
	retryMaxAttempts = 1
	retrySleepFn = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() {
		retryMaxAttempts = oldMax
		retrySleepFn = oldSleep
	})
}

// lastAssistantText آخرین متن دستیار در گفتگو.
func lastAssistantText(conv *Conversation) string {
	for i := len(conv.Messages) - 1; i >= 0; i-- {
		if conv.Messages[i].Role == "assistant" && strings.TrimSpace(conv.Messages[i].Content) != "" {
			return conv.Messages[i].Content
		}
	}
	return ""
}

// TestFallbackModelRetriesTransientFailure مسیر کامل: ۵۰۳ → مدل جایگزین → پاسخ.
func TestFallbackModelRetriesTransientFailure(t *testing.T) {
	withSingleAttempt(t)
	env := newE2E(t,
		scenarioStep{Status: 503, StatusBody: `{"error":{"message":"overloaded"}}`, ReqNote: "primary 503"},
		scenarioStep{Text: "پاسخ از مدل جایگزین", ReqNote: "fallback success"},
	)
	primary := env.app.settings.Model
	env.app.mu.Lock()
	env.app.settings.Providers[0].FallbackModel = "fallback-model"
	env.app.mu.Unlock()

	conv := env.send("سلام")

	reqs := env.model.requests()
	if len(reqs) != 2 {
		t.Fatalf("expected exactly 2 requests (primary + one fallback), got %d", len(reqs))
	}
	if reqs[0].Model != primary {
		t.Errorf("first request model = %q, want primary %q", reqs[0].Model, primary)
	}
	if reqs[1].Model != "fallback-model" {
		t.Errorf("second request model = %q, want fallback-model", reqs[1].Model)
	}
	if got := lastAssistantText(conv); !strings.Contains(got, "پاسخ از مدل جایگزین") {
		t.Errorf("final answer must come from the fallback model, got %q", got)
	}
	if ev := env.lastEvent("chat:error"); ev != nil {
		t.Fatalf("fallback must not surface an error event: %+v", ev.data)
	}
	notice := ""
	for _, n := range env.noticesText() {
		if strings.Contains(n, "مدل جایگزین") && strings.Contains(n, "fallback-model") && strings.Contains(n, primary) {
			notice = n
			break
		}
	}
	if notice == "" {
		t.Fatalf("a Persian notice naming both models is required, notices=%v", env.noticesText())
	}
}

// TestNoFallbackWhenNotConfigured بدون FallbackModel هیچ درخواست دومی نمی‌رود.
func TestNoFallbackWhenNotConfigured(t *testing.T) {
	withSingleAttempt(t)
	env := newE2E(t,
		scenarioStep{Status: 500, StatusBody: `{"error":{"message":"server exploded"}}`, ReqNote: "primary 500"},
	)

	env.send("سلام")

	if n := env.model.count(); n != 1 {
		t.Fatalf("without a fallback model exactly 1 request is expected, got %d", n)
	}
	if ev := env.lastEvent("chat:error"); ev == nil {
		t.Fatal("the provider error must reach the user")
	}
	for _, n := range env.noticesText() {
		if strings.Contains(n, "مدل جایگزین") {
			t.Fatalf("no fallback notice may be shown without a fallback model: %q", n)
		}
	}
}

// TestFallbackNotUsedForNonTransientErrors خطای ۴۰۰ (درخواست/تنظیمات) با مدل
// دیگر هم شکست می‌خورد؛ مدل نباید عوض شود.
func TestFallbackNotUsedForNonTransientErrors(t *testing.T) {
	withSingleAttempt(t)
	env := newE2E(t,
		scenarioStep{Status: 400, StatusBody: `{"error":{"message":"invalid request"}}`, ReqNote: "primary 400"},
	)
	env.app.mu.Lock()
	env.app.settings.Providers[0].FallbackModel = "fallback-model"
	env.app.mu.Unlock()

	env.send("سلام")

	reqs := env.model.requests()
	if len(reqs) != 1 {
		t.Fatalf("non-transient 400 must not trigger a fallback attempt, got %d requests", len(reqs))
	}
	for _, r := range reqs {
		if r.Model == "fallback-model" {
			t.Fatal("fallback model must not be used for a non-transient error")
		}
	}
	if ev := env.lastEvent("chat:error"); ev == nil {
		t.Fatalf("the 400 must be reported to the user")
	}
}

// TestFallbackModelEqualsPrimaryHasNoLoop مقایسهٔ نام مدل: اگر جایگزین همان
// مدل اصلی باشد، هیچ تلاش دومی (و هیچ اعلانی) ساخته نمی‌شود.
func TestFallbackModelEqualsPrimaryHasNoLoop(t *testing.T) {
	withSingleAttempt(t)
	env := newE2E(t,
		scenarioStep{Status: 503, StatusBody: `{"error":{"message":"overloaded"}}`, ReqNote: "primary 503"},
	)
	env.app.mu.Lock()
	env.app.settings.Providers[0].FallbackModel = env.app.settings.Model
	env.app.mu.Unlock()

	env.send("سلام")

	if n := env.model.count(); n != 1 {
		t.Fatalf("fallback equal to the primary model must not retry, got %d requests", n)
	}
	if ev := env.lastEvent("chat:error"); ev == nil {
		t.Fatalf("the provider error must still reach the user")
	}
	_ = fmt.Sprintf // keep fmt for future assertions
}
