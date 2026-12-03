// تست‌های «رد شدن یک نوشتن در یک دور، بقیهٔ نوشتن‌های همان دور را متوقف
// می‌کند» (roundreject.go).
//
// پوشش:
//  1. سه نوشتن در یک دسته، رد پاسخ دادن به اولی → فایل دوم و سوم نوشته
//     نمی‌شوند، هیچ مودال دیگری نشان داده نمی‌شود (پس کاربر یک رد بیشتر
//     نمی‌دهد) و پیام‌ها از مدل می‌خواهند اول دلیل رد را بپرسد.
//  2. رد شدن در یک دور، دور بعدی (پس از پاسخ کاربر) را قفل نمی‌کند.
//  3. تصمیم «آیا ممکن است کاربر رد کند؟» — پایهٔ ترتیبی‌شدن نوشتن‌ها.
package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// autoResponder تا وقتی بسته شود، به هر مودال تأییدی که ثبت می‌شود پاسخ
// می‌دهد و تعداد مودال‌های دیده‌شده را نگه می‌دارد. با polling روی
// a.changes.confirms کار می‌کند (مستقل از شکل رویداد UI).
func autoResponder(a *App, allow bool) (stop func() int) {
	var mu sync.Mutex
	seen := map[string]bool{}
	count := 0
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			a.changes.mu.Lock()
			var id string
			for k := range a.changes.confirms {
				if !seen[k] {
					id = k
					break
				}
			}
			a.changes.mu.Unlock()
			if id != "" {
				mu.Lock()
				seen[id] = true
				count++
				mu.Unlock()
				_ = a.RespondFileConfirm(id, allow)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	var once sync.Once
	return func() int {
		once.Do(func() { close(done) })
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		return count
	}
}

// ─────────────────────────────────────────────── ۱. توقف بقیهٔ دسته

func TestRejectedWriteStopsRestOfBatch(t *testing.T) {
	a := newTestApp(t)
	a.settings.EditMode = "review_each"
	a.settings.ConfirmFileWrites = true
	a.ctx = context.Background() // شبیه‌سازی UI فعال (مودال در دسترس است)
	ws := a.settings.WorkspacePath
	stop := autoResponder(a, false)

	tasks := []toolBatchTask{
		{call: batchCall("w1", "write_file", `{"path":"one.txt","content":"one\n"}`), exec: true},
		{call: batchCall("w2", "write_file", `{"path":"two.txt","content":"two\n"}`), exec: true},
		{call: batchCall("w3", "write_file", `{"path":"three.txt","content":"three\n"}`), exec: true},
	}
	out := a.executeToolCalls(context.Background(), "conv", tasks, false, a.execToolCtx)

	if out[0].ok || !strings.Contains(out[0].result, "REJECTED") {
		t.Fatalf("first write must be rejected: ok=%v %q", out[0].ok, out[0].result)
	}
	for i := 1; i < 3; i++ {
		if out[i].ok {
			t.Fatalf("write %d must NOT run after the rejection: %q", i+1, out[i].result)
		}
		if !strings.Contains(out[i].result, "SKIPPED") {
			t.Fatalf("write %d must report SKIPPED, got %q", i+1, out[i].result)
		}
		if !strings.Contains(out[i].result, "ask the user why") {
			t.Fatalf("write %d must tell the model to ask why: %q", i+1, out[i].result)
		}
		if !strings.Contains(out[i].result, "one.txt") {
			t.Fatalf("write %d must name the rejected change: %q", i+1, out[i].result)
		}
	}
	if !strings.Contains(out[0].result, "ask the user why") {
		t.Fatalf("the rejection itself must ask why: %q", out[0].result)
	}

	for _, rel := range []string{"one.txt", "two.txt", "three.txt"} {
		if _, err := os.Stat(filepath.Join(ws, rel)); !os.IsNotExist(err) {
			t.Fatalf("%s must not exist after the rejection (err=%v)", rel, err)
		}
	}
	if got := stop(); got != 1 {
		t.Fatalf("only the first change may prompt the user, got %d dialogs", got)
	}
	// فقط همان یک تغییر ردشده در پنل تغییرات ثبت می‌شود.
	rejected := 0
	for _, ch := range a.GetFileChanges() {
		if ch.Rejected {
			rejected++
		}
	}
	if rejected != 1 {
		t.Fatalf("exactly one rejected record expected, got %d", rejected)
	}
}

// ─────────────────────────────────────────────── ۲. دور بعد آزاد است

func TestRejectedWriteDoesNotBlockNextBatch(t *testing.T) {
	a := newTestApp(t)
	a.settings.EditMode = "review_each"
	a.settings.ConfirmFileWrites = true
	a.ctx = context.Background()
	ws := a.settings.WorkspacePath

	// دور اول: کاربر رد می‌کند.
	stopReject := autoResponder(a, false)
	first := []toolBatchTask{
		{call: batchCall("w1", "write_file", `{"path":"a.txt","content":"a\n"}`), exec: true},
	}
	if out := a.executeToolCalls(context.Background(), "conv", first, false, a.execToolCtx); out[0].ok {
		t.Fatal("the rejected write must fail")
	}
	stopReject()

	// دور دوم (کاربر پاسخ داده و مسیر تازه تأیید می‌شود): رد قبلی نباید مانع شود.
	stopAccept := autoResponder(a, true)
	defer stopAccept()
	second := []toolBatchTask{
		{call: batchCall("w2", "write_file", `{"path":"b.txt","content":"b\n"}`), exec: true},
	}
	out := a.executeToolCalls(context.Background(), "conv", second, false, a.execToolCtx)
	if !out[0].ok {
		t.Fatalf("a new batch after a rejection must be able to write: %q", out[0].result)
	}
	if data, err := os.ReadFile(filepath.Join(ws, "b.txt")); err != nil || string(data) != "b\n" {
		t.Fatalf("b.txt: %q err=%v", string(data), err)
	}
}

// ─────────────────────────────────────────────── ۳. تصمیم ترتیبی‌شدن

func TestRoundWritesMayAskUser(t *testing.T) {
	cases := []struct {
		name   string
		mode   string
		call   apiToolCall
		mayAsk bool
	}{
		{"auto plain write", "auto", batchCall("1", "write_file", `{"path":"a.txt","content":"x"}`), false},
		{"auto edit", "auto", batchCall("2", "edit_file", `{"path":"a.txt","old_string":"x","new_string":"y"}`), false},
		{"review_each", "review_each", batchCall("3", "write_file", `{"path":"a.txt","content":"x"}`), true},
		{"auto protected file", "auto", batchCall("4", "write_file", `{"path":".env","content":"K=V"}`), true},
		{"auto delete", "auto", batchCall("5", "delete_path", `{"path":"a.txt"}`), true},
		{"auto protected move target", "auto", batchCall("6", "move_path", `{"from":"a.txt","to":".env"}`), true},
	}
	for _, c := range cases {
		a := newTestApp(t)
		a.settings.EditMode = c.mode
		tasks := []toolBatchTask{{call: c.call, exec: true}}
		if got := a.roundWritesMayAskUser(tasks); got != c.mayAsk {
			t.Errorf("%s: roundWritesMayAskUser = %v, want %v", c.name, got, c.mayAsk)
		}
	}
}
