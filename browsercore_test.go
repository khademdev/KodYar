package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestEdgeCoreCandidatesAreVersionedAndOrdered — نصب Edge روی بعضی ویندوزها
// زیر EdgeCore\<version>\msedge.exe است؛ باید همهٔ نسخه‌ها و جدیدترین اول
// کاندید شوند (findBrowserExecutable اولین موجود را برمی‌دارد).
func TestEdgeCoreCandidatesAreVersionedAndOrdered(t *testing.T) {
	base := filepath.Join(t.TempDir(), "EdgeCore")
	// 99 عمداً امده تا مقایسهٔ رشتهای را بگیرد: "99" بزرگتر از "158" است،
	// ولی نسخهٔ 158 جدیدتر است.
	for _, v := range []string{"158.0.4370.45", "99.0.1.2", "160.0.1.2"} {
		dir := filepath.Join(base, v)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "msedge.exe"), []byte("x"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	// یک فایل (نه پوشه) هم بگذاریم تا رد شود.
	if err := os.WriteFile(filepath.Join(base, "SetupMetrics"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := edgeCoreCandidates(base)
	want := []string{
		filepath.Join(base, "160.0.1.2", "msedge.exe"),
		filepath.Join(base, "158.0.4370.45", "msedge.exe"),
		filepath.Join(base, "99.0.1.2", "msedge.exe"),
	}
	if len(got) != len(want) {
		t.Fatalf("edgeCoreCandidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidate %d = %q, want %q (newest first)", i, got[i], want[i])
		}
	}
}

// TestVersionGreaterIsNumeric — مقایسهٔ نسخه باید عددی باشد، نه رشته‌ای
// ("158" جدیدتر از "99" است).
func TestVersionGreaterIsNumeric(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"158.0.4370.45", "99.0.1.2", true},
		{"99.0.1.2", "158.0.4370.45", false},
		{"1.2.10", "1.2.9", true},
		{"160.0.1.2", "160.0.1.2", false},
		{"160.0.1", "160.0.1.2", false},
		{"beta", "alpha", true},
	}
	for _, c := range cases {
		if got := versionGreater(c.a, c.b); got != c.want {
			t.Errorf("versionGreater(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// TestBrowserCandidatesIncludeBrave — Brave هم مرورگر Chromium است و باید
// کاندید باشد (ویندوز: BraveSoftware\Brave-Browser\Application\brave.exe).
func TestBrowserCandidatesIncludeBrave(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific install layout")
	}
	root := t.TempDir()
	t.Setenv("ProgramFiles", root)
	want := filepath.Join(root, "BraveSoftware", "Brave-Browser", "Application", "brave.exe")
	for _, got := range browserExecutableCandidates() {
		if got == want {
			return
		}
	}
	t.Fatalf("Brave candidate %q missing from browserExecutableCandidates()", want)
}

// TestEdgeCoreCandidatesMissingDir — نبودِ پوشه باید فهرست خالی بدهد، نه خطا.
func TestEdgeCoreCandidatesMissingDir(t *testing.T) {
	if got := edgeCoreCandidates(filepath.Join(t.TempDir(), "nope")); got != nil {
		t.Fatalf("missing dir returned %v, want nil", got)
	}
}

// TestFindBrowserExecutableFindsEdgeCoreInstall — اگر روی این ماشین Edge در
// چیدمان EdgeCore نصب شده باشد، پیدا شدنش الزامی است؛ پیش‌تر فقط
// Microsoft\Edge\Application بررسی می‌شد و ابزار «مرورگر نصب نیست» می‌گفت.
func TestFindBrowserExecutableFindsEdgeCoreInstall(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("EdgeCore layout is Windows-specific")
	}
	var installed []string
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if root := os.Getenv(env); root != "" {
			installed = append(installed, edgeCoreCandidates(filepath.Join(root, "Microsoft", "EdgeCore"))...)
		}
	}
	exists := false
	for _, p := range installed {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			exists = true
			break
		}
	}
	if !exists {
		t.Skip("no EdgeCore-layout Edge on this machine")
	}
	got, err := findBrowserExecutable()
	if err != nil {
		t.Fatalf("findBrowserExecutable: %v (Edge exists under EdgeCore)", err)
	}
	if st, err := os.Stat(got); err != nil || st.IsDir() {
		t.Fatalf("findBrowserExecutable returned %q which is not a file", got)
	}
}
