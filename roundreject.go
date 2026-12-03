// رد شدن یک نوشتن در یک دور، بقیهٔ نوشتن‌های همان دور را متوقف می‌کند.
//
// چرا: ایجنت در یک پیام می‌تواند چند فایل را بنویسد (write_file/edit_file/
// apply_patch/delete/move). وقتی کاربر یکی از این تغییرها را رد می‌کند،
// ادامه‌دادنِ بقیه بی‌فایده و حتی مخرب است: مدل هنوز نمی‌داند چرا رد شد،
// پس بقیهٔ فایل‌ها را با همان فرض اشتباه می‌نویسد (در گزارش واقعی، رد شدن
// `index.html` مانع نوشته‌شدن `style.css` نشد) و کاربر باید یکی‌یکی رد کند.
//
// رفتار تازه: اولین ردِ یک دور در نگهبانِ همان دور ثبت می‌شود؛ هر نوشتن بعدی
// در همان دور پیش از محاسبهٔ diff و پیش از هر مودال، با پیام «اجرا نشد»
// برمی‌گردد و از مدل می‌خواهد اول دلیل رد را از کاربر بپرسد. نگهبان به
// context همان دسته بسته است، پس دور بعد (پس از پاسخ کاربر) آزاد است.
package main

import (
	"context"
	"sync"
)

// roundRejectGuard وضعیت «در این دور یک نوشتن رد شد» را نگه می‌دارد.
// صفر‌مقدار معتبر و بی‌اثر است (هنوز چیزی رد نشده).
type roundRejectGuard struct {
	mu   sync.Mutex
	path string // مسیر اولین تغییر ردشده (برای پیام دقیق به مدل)
}

// roundRejectCtxKey کلید نگهبان در context.
type roundRejectCtxKey struct{}

// withRoundRejectGuard نگهبان دور را در context می‌گذارد. اگر از قبل
// نگهبانی هست، همان برگردانده می‌شود تا یک دسته دو نگهبان نداشته باشد.
func withRoundRejectGuard(ctx context.Context) (context.Context, *roundRejectGuard) {
	if ctx == nil {
		ctx = context.Background()
	}
	if g, ok := ctx.Value(roundRejectCtxKey{}).(*roundRejectGuard); ok && g != nil {
		return ctx, g
	}
	g := &roundRejectGuard{}
	return context.WithValue(ctx, roundRejectCtxKey{}, g), g
}

// roundRejectGuardFrom نگهبان این context (اگر باشد). ctx می‌تواند nil باشد:
// بعضی مسیرهای مستقیم ابزار (و تست‌ها) بدون context صدا زده می‌شوند.
func roundRejectGuardFrom(ctx context.Context) *roundRejectGuard {
	if ctx == nil {
		return nil
	}
	g, _ := ctx.Value(roundRejectCtxKey{}).(*roundRejectGuard)
	return g
}

// noteRejectedWrite اولین تغییر ردشدهٔ دور را ثبت می‌کند؛ ردهای بعدی مسیر
// اول را عوض نمی‌کنند (پیام‌ها به همان علت اول اشاره می‌کنند).
func (g *roundRejectGuard) noteRejectedWrite(path string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.path == "" {
		g.path = path
	}
}

// rejectedPath مسیر اولین تغییر ردشده و اینکه چیزی رد شده یا نه.
func (g *roundRejectGuard) rejectedPath() (string, bool) {
	if g == nil {
		return "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.path, g.path != ""
}

// noteRoundRejectedWrite ثبت رد شدن تغییر rel در دورِ ctx.
func noteRoundRejectedWrite(ctx context.Context, rel string) {
	roundRejectGuardFrom(ctx).noteRejectedWrite(rel)
}

// skipWriteAfterRoundReject پیام «اجرا نشد» برای یک نوشتنِ بعدی در همان
// دور، یا رشتهٔ خالی اگر چیزی رد نشده است. پیام صریح است که روی دیسک چیزی
// عوض نشده و مدل باید اول دلیل رد را بپرسد.
func skipWriteAfterRoundReject(ctx context.Context, rel string) string {
	blocked, ok := roundRejectGuardFrom(ctx).rejectedPath()
	if !ok {
		return ""
	}
	return "SKIPPED (not run): the user REJECTED the earlier change to '" + blocked +
		"' in this same batch, so this change to '" + rel + "' and every other file change" +
		" of the batch were NOT executed — nothing on disk was touched by this call." +
		" Do NOT retry the write and do not write any other file now: first ask the user" +
		" why they rejected '" + blocked + "' (and wait for their answer), then propose" +
		" the corrected approach."
}
