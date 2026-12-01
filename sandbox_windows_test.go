//go:build windows

// تست‌های واقعی سندباکس ویندوز (نه mock). هر تست یک فرایند واقعی داخل
// AppContainer اجرا می‌کند و مرزهای امنیتی را با اثر روی فایل‌سیستم اثبات
// می‌کند: نوشتن در پوشه‌ی کاری مجاز، نوشتن بیرون از آن ممنوع، خواندن
// پروفایل کاربر ممنوع، و پایان مهلت کل درخت فرایند را می‌کشد.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sandboxTestPolicy(t *testing.T) (*sandboxPolicy, string) {
	t.Helper()
	ws := t.TempDir()
	return &sandboxPolicy{Workspace: ws, AllowNetwork: false}, ws
}

func TestSandboxRunsCommandAndWritesWorkspace(t *testing.T) {
	if !sandboxSupported() {
		t.Skip("sandbox not supported on this platform")
	}
	pol, ws := sandboxTestPolicy(t)
	out, code, err := runSandboxedShell(context.Background(), ws,
		`echo hello-sandbox && echo inside>inside.txt`, 90*time.Second, nil, pol)
	if err != nil || code != 0 || !strings.Contains(out, "hello-sandbox") {
		t.Fatalf("sandboxed command failed: out=%q code=%d err=%v", out, code, err)
	}
	b, rerr := os.ReadFile(filepath.Join(ws, "inside.txt"))
	if rerr != nil || !strings.Contains(string(b), "inside") {
		t.Fatalf("sandbox must allow writing inside the workspace: %q, %v", b, rerr)
	}

	// شمارش پوشه با for — همان مسیر FindFirstFile که ابزارهای واقعی
	// استفاده می‌کنند و باید فایل ساخته‌شده را ببینند؛ خودِ dir هم حالا
	// لیست‌کننده‌ی داخلی سندباکس دارد (sandbox_windows_dir_test.go).
	out2, code2, err2 := runSandboxedShell(context.Background(), ws,
		`for %f in (*) do @echo FOUND:%f`, 90*time.Second, nil, pol)
	if err2 != nil || code2 != 0 || !strings.Contains(out2, "FOUND:inside.txt") {
		t.Fatalf("sandboxed listing failed: out=%q code=%d err=%v", out2, code2, err2)
	}
	if strings.Contains(out2, "Access is denied") {
		t.Fatalf("sandbox output leaked a denial message: %q", out2)
	}
}

func TestSandboxBlocksWriteOutsideWorkspace(t *testing.T) {
	if !sandboxSupported() {
		t.Skip("sandbox not supported on this platform")
	}
	pol, ws := sandboxTestPolicy(t)
	// مسیر واقعی پروفایل کاربر (پیش از بازنویسی env در سندباکس).
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	target := filepath.Join(base, fmt.Sprintf("kodyar-sandbox-escape-%d.txt", time.Now().UnixNano()))
	defer os.Remove(target)

	cmd := `echo escaped>"` + target + `"`
	out, _, _ := runSandboxedShell(context.Background(), ws, cmd, 90*time.Second, nil, pol)
	if _, statErr := os.Stat(target); statErr == nil {
		t.Fatalf("sandbox allowed writing outside the workspace: %s (out=%q)", target, out)
	}
}

func TestSandboxBlocksReadingUserProfile(t *testing.T) {
	if !sandboxSupported() {
		t.Skip("sandbox not supported on this platform")
	}
	pol, ws := sandboxTestPolicy(t)
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		t.Skip("no local appdata to test against")
	}
	secret := filepath.Join(base, fmt.Sprintf("kodyar-sandbox-secret-%d.txt", time.Now().UnixNano()))
	if err := os.WriteFile(secret, []byte("TOP-SECRET-MARKER"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(secret)

	out, _, _ := runSandboxedShell(context.Background(), ws,
		`type "`+secret+`"`, 90*time.Second, nil, pol)
	if strings.Contains(out, "TOP-SECRET-MARKER") {
		t.Fatalf("sandbox leaked a file from the user profile: %q", out)
	}
}

func TestSandboxTimeoutKillsProcessTree(t *testing.T) {
	if !sandboxSupported() {
		t.Skip("sandbox not supported on this platform")
	}
	pol, ws := sandboxTestPolicy(t)
	start := time.Now()
	_, _, err := runSandboxedShell(context.Background(), ws,
		`ping -n 30 127.0.0.1`, 1500*time.Millisecond, nil, pol)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if elapsed > 15*time.Second {
		t.Fatalf("sandbox timeout did not kill the tree in time: %s", elapsed)
	}
}

func TestSandboxEnvironmentIsolated(t *testing.T) {
	home, err := sandboxHome()
	if err != nil {
		t.Fatal(err)
	}
	block := string(utf16BlockToString(sandboxEnvironment(home, false)))
	for _, want := range []string{
		"USERPROFILE=" + home,
		"TEMP=" + filepath.Join(home, "tmp"),
		"GOCACHE=" + filepath.Join(home, "go", "cache"),
		"KODYAR_SANDBOX=1",
		"KODYAR_SANDBOX_NETWORK=0",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("sandbox environment missing %q", want)
		}
	}
	// GOROOT باید در بلوک باشد — بدون آن نسخه‌ی trimmed go داخل
	// AppContainer با «GOROOT is not set» می‌میرد (تست دستورهای مرکب).
	if root := sandboxGoRoot(); root != "" && !strings.Contains(block, "GOROOT="+root) {
		t.Fatalf("sandbox environment must carry GOROOT=%q", root)
	}
}

// TestSandboxRegrantsStaleMarker رگرسیون «نشانه‌ی کهنه‌ی grant»: اگر پوشه‌ی
// ابزارها بازنصب/به‌روزرسانی شود و ACE اختصاصی سندباکس برود ولی نشانه‌ی ماندگار
// بماند، اعطای بعدی نباید بی‌صدا رد شود. اندازه‌گیری‌شده: بدون ACE، اجرای
// مستقیم یک exe در آن پوشه با 0xC0000135 (STATUS_DLL_NOT_FOUND) می‌میرد — همان
// شکستی که ابزارهای نصبی در پروفایل کاربر (git/python/bun) می‌دهند.
func TestSandboxRegrantsStaleMarker(t *testing.T) {
	if !sandboxSupported() {
		t.Skip("sandbox not supported on this platform")
	}
	sid, _, err := sandboxIdentity()
	if err != nil {
		t.Fatalf("sandbox identity: %v", err)
	}
	dir := t.TempDir()
	src := filepath.Join(os.Getenv("SystemRoot"), "System32", "hostname.exe")
	data, rerr := os.ReadFile(src)
	if rerr != nil {
		t.Fatalf("read %s: %v", src, rerr)
	}
	exe := filepath.Join(dir, "hostname-probe.exe")
	if werr := os.WriteFile(exe, data, 0o700); werr != nil {
		t.Fatal(werr)
	}
	t.Cleanup(func() {
		_ = sandboxRemoveACE(sid, dir)
		_ = os.Remove(filepath.Join(sandboxCacheDir(), markerName(dir, "RX")))
		sandboxGrantMu.Lock()
		delete(sandboxGranted, grantKey(dir, "RX"))
		delete(sandboxGrantFailed, grantKey(dir, "RX"))
		sandboxGrantMu.Unlock()
	})

	// پیش‌شرط: نشانه می‌گوید «قبلاً اعطا شد» ولی ACE نیست — مثل بازنصب
	// ابزار در همان مسیر. ACE غایب همان چیزی است که اجرای مستقیم را با
	// 0xC0000135 می‌کشد.
	writeGrantMarker(dir, sid, "RX")
	_ = sandboxRemoveACE(sid, dir)
	if sandboxACECovers(dir, sid, "RX") {
		t.Fatalf("precondition: %s must not carry an RX ACE for the sandbox SID", dir)
	}
	if err := sandboxGrantACE(sid, dir, "RX", true); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if !sandboxACECovers(dir, sid, "RX") {
		t.Fatal("a stale grant marker must not stop re-granting the missing ACE")
	}
	pol, ws := sandboxTestPolicy(t)
	out, code, rerr := runSandboxedShell(context.Background(), ws, `"`+exe+`"`, 90*time.Second, nil, pol)
	if rerr != nil || code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("a tool in the re-granted directory must run in the sandbox: code=%x err=%v out=%q", uint32(code), rerr, out)
	}

	// همان سنجش برای کش درون‌حافظه‌ای: ACE را می‌بریم (بازنصب وسط همین سشن)
	// ولی sandboxGranted دست‌نخورده می‌ماند؛ اعطای بعدی باید دوباره بنویسد،
	// وگرنه پوشه تا پایان اجرا با 0xC0000135 قفل می‌ماند.
	_ = sandboxRemoveACE(sid, dir)
	if sandboxACECovers(dir, sid, "RX") {
		t.Fatal("precondition: the ACE must be gone before the cached-grant check")
	}
	if err := sandboxGrantACE(sid, dir, "RX", true); err != nil {
		t.Fatalf("cached grant: %v", err)
	}
	if !sandboxACECovers(dir, sid, "RX") {
		t.Fatal("a stale in-memory grant cache must not stop re-granting the missing ACE")
	}
	out, code, rerr = runSandboxedShell(context.Background(), ws, `"`+exe+`"`, 90*time.Second, nil, pol)
	if rerr != nil || code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("a tool must keep running after a mid-session re-grant: code=%x err=%v out=%q", uint32(code), rerr, out)
	}
}

// TestSandboxRetriesFailedGrantAfterCooldown رگرسیون کش کهنه‌ی «شکست»: پوشه‌ای
// که یک‌بار قابل اعطا نبود نباید تا ری‌استارت اپ قفل بماند، ولی در مهلت کوتاه
// هم نباید هر دستور یک icacls شکست‌خورنده صرف کند.
func TestSandboxRetriesFailedGrantAfterCooldown(t *testing.T) {
	if !sandboxSupported() {
		t.Skip("sandbox not supported on this platform")
	}
	sid, _, err := sandboxIdentity()
	if err != nil {
		t.Fatalf("sandbox identity: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "locked")
	if merr := os.Mkdir(dir, 0o700); merr != nil {
		t.Fatal(merr)
	}
	key := grantKey(dir, "RX")
	oldRetry := sandboxGrantFailedRetryAfter
	icacls := func(args ...string) (string, error) {
		cmd := exec.Command("icacls", args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flagNoWindow}
		out, cerr := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), cerr
	}
	t.Cleanup(func() {
		sandboxGrantFailedRetryAfter = oldRetry
		_ = sandboxRemoveACE(sid, dir)
		_ = os.Remove(filepath.Join(sandboxCacheDir(), markerName(dir, "RX")))
		sandboxGrantMu.Lock()
		delete(sandboxGranted, key)
		delete(sandboxGrantFailed, key)
		sandboxGrantMu.Unlock()
	})

	// ۱) شکست اول **واقعی** است، نه شبیه‌سازی: ACL پوشه را با SID ویژهٔ «OWNER
	// RIGHTS» (S-1-3-4) به «فقط حذف» تغییر می‌دهیم. از آن به بعد حتی حق ضمنی
	// مالک برای نوشتن DACL هم کار نمی‌کند (اندازه‌گیری شد)، پس خودِ
	// `icacls /grant` با Access is denied شکست می‌خورد — همان چیزی که روی یک
	// پوشهٔ ابزار موقتاً قفل‌شده رخ می‌دهد — در حالی که حق DELETE باقی می‌ماند
	// تا بتوان همان پوشه را مثل بازنصب ابزار پاک و از نو ساخت.
	sandboxGrantFailedRetryAfter = 1 * time.Second
	if out, gerr := icacls(dir, "/inheritance:r"); gerr != nil {
		t.Fatalf("icacls /inheritance:r: %v (%s)", gerr, out)
	}
	if out, gerr := icacls(dir, "/grant:r", "*S-1-3-4:(D)"); gerr != nil {
		t.Fatalf("icacls /grant:r OWNER RIGHTS delete-only: %v (%s)", gerr, out)
	}
	gerr := sandboxGrantACE(sid, dir, "RX", true)
	if gerr == nil {
		t.Fatal("expected the real icacls grant to fail on a delete-only directory")
	}
	if !strings.Contains(gerr.Error(), "Access is denied") {
		t.Fatalf("the first failure must be a real icacls denial, got: %v", gerr)
	}
	sandboxGrantMu.Lock()
	_, failed := sandboxGrantFailed[key]
	sandboxGrantMu.Unlock()
	if !failed {
		t.Fatal("a failed icacls grant must be recorded for the retry cooldown")
	}

	// ۲) در مهلت، همان شکست دوباره تلاش نمی‌شود (هزینه‌ی icacls هر دستور).
	if err := sandboxGrantACE(sid, dir, "RX", true); err != nil {
		t.Fatalf("grant within cooldown: %v", err)
	}
	if sandboxACECovers(dir, sid, "RX") {
		t.Fatal("a fresh icacls failure must not be retried within the cooldown")
	}

	// ۳) همان مسیر قابل‌اعطا می‌شود (مثل بازنصب ابزار: پوشه پاک و دوباره ساخته
	// می‌شود و ACL تازه از والد می‌گیرد)، مهلت هم می‌گذرد. حالا در همین سشن،
	// بدون ری‌استارت، باید دوباره تلاش شود.
	if rerr := os.Remove(dir); rerr != nil {
		t.Fatalf("remove the delete-only directory (its DELETE right must allow this): %v", rerr)
	}
	if merr := os.Mkdir(dir, 0o700); merr != nil {
		t.Fatal(merr)
	}
	time.Sleep(sandboxGrantFailedRetryAfter + 200*time.Millisecond)
	if err := sandboxGrantACE(sid, dir, "RX", true); err != nil {
		t.Fatalf("grant after cooldown: %v", err)
	}
	if !sandboxACECovers(dir, sid, "RX") {
		t.Fatal("an expired icacls failure must be retried within the same session")
	}
	sandboxGrantMu.Lock()
	_, stillFailed := sandboxGrantFailed[key]
	sandboxGrantMu.Unlock()
	if stillFailed {
		t.Fatal("a successful retry must clear the failure cache")
	}

	// ۴) مسیر واقعی: ابزاری در همان پوشه بعد از تلاش دوباره اجرا می‌شود.
	src := filepath.Join(os.Getenv("SystemRoot"), "System32", "hostname.exe")
	data, rerr := os.ReadFile(src)
	if rerr != nil {
		t.Fatalf("read %s: %v", src, rerr)
	}
	exe := filepath.Join(dir, "hostname-probe.exe")
	if werr := os.WriteFile(exe, data, 0o700); werr != nil {
		t.Fatal(werr)
	}
	pol, ws := sandboxTestPolicy(t)
	out, code, rerr := runSandboxedShell(context.Background(), ws, `"`+exe+`"`, 90*time.Second, nil, pol)
	if rerr != nil || code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("a tool must run after the post-cooldown retry: code=%x err=%v out=%q", uint32(code), rerr, out)
	}
}

// TestSandboxTraversePermAccepted رگرسیون فرم حق «عبور»: icacls حق X را فقط
// به شکل "(X)" می‌پذیرد؛ فرم "X" با کد ۸۷ رد می‌شد و آن‌وقت هیچ‌یک از
// traverseهای سندباکس (مسیر ابزارها مثل Go) باز نمی‌شد.
func TestSandboxTraversePermAccepted(t *testing.T) {
	if !sandboxSupported() {
		t.Skip("sandbox not supported on this platform")
	}
	dir := t.TempDir()
	// SID = Authenticated Users؛ فقط برای آزمودن پذیرش سینتکس icacls.
	if err := sandboxGrantACE("S-1-5-11", dir, sandboxPermTraverse, false); err != nil {
		t.Fatalf("icacls rejected the traverse right %q: %v", sandboxPermTraverse, err)
	}
}

// utf16BlockToString برای assert کردن بلوک env (جداشده با NUL) در تست.
func utf16BlockToString(u []uint16) []byte {
	b := make([]byte, 0, len(u))
	for _, r := range u {
		if r == 0 {
			b = append(b, '|')
			continue
		}
		b = append(b, byte(r))
	}
	return b
}
