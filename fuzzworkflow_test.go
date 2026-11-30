// نگهبان workflow شبانهٔ fuzz: فهرست ماتریس باید دقیقاً همان تارگت‌هایی باشد
// که در سورس تعریف شده‌اند — نه کمتر (تارگت فراموش‌شده) و نه بیشتر (تارگت
// حذف‌شده که هر شب شکست می‌خورد). مثل بقیهٔ نگهبان‌های CI، این تست فقط فایل
// را می‌خواند و شبکه لازم ندارد.
package main

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const fuzzWorkflowPath = ".github/workflows/fuzz.yml"

// fuzzFuncDef تابع‌های fuzz واقعی را در پکیج ریشه پیدا می‌کند.
var fuzzFuncDef = regexp.MustCompile(`^func (Fuzz[A-Za-z0-9_]+)\(f \*testing\.F\)`)

// fuzzMatrixEntry یک ورودی ماتریس با نام تارگت است.
var fuzzMatrixEntry = regexp.MustCompile(`(?m)^\s+-\s+(Fuzz[A-Za-z0-9_]+)\s*$`)

// definedFuzzTargets همهٔ تابع‌های fuzz در فایل‌های Go ریشهٔ مخزن را برمی‌گرداند.
func definedFuzzTargets(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if m := fuzzFuncDef.FindStringSubmatch(line); m != nil {
				out = append(out, m[1])
			}
		}
	}
	// تارگت‌های fuzz در فایل‌های تست تعریف می‌شوند؛ آن‌ها را هم بخوانیم.
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if m := fuzzFuncDef.FindStringSubmatch(line); m != nil {
				out = append(out, m[1])
			}
		}
	}
	sort.Strings(out)
	return out
}

// TestFuzzWorkflowCoversEveryFuzzTarget — ماتریس workflow و تارگت‌های سورس
// باید یک مجموعه باشند؛ حذف/افزودن تارگت بدون به‌روزرسانی ماتریس قرمز می‌شود.
func TestFuzzWorkflowCoversEveryFuzzTarget(t *testing.T) {
	defined := definedFuzzTargets(t)
	if len(defined) == 0 {
		t.Fatal("no fuzz target found in the package; the discovery regexp is stale")
	}

	raw, err := os.ReadFile(fuzzWorkflowPath)
	if err != nil {
		t.Fatalf("%s: %v", fuzzWorkflowPath, err)
	}
	listed := map[string]bool{}
	for _, m := range fuzzMatrixEntry.FindAllStringSubmatch(string(raw), -1) {
		listed[m[1]] = true
	}
	if len(listed) == 0 {
		t.Fatalf("%s: no matrix target found; parse the workflow again", fuzzWorkflowPath)
	}

	for _, name := range defined {
		if !listed[name] {
			t.Errorf("%s: fuzz target %s is not in the matrix (it would never run)", fuzzWorkflowPath, name)
		}
	}
	known := map[string]bool{}
	for _, name := range defined {
		known[name] = true
	}
	for name := range listed {
		if !known[name] {
			t.Errorf("%s: matrix lists %s but no such fuzz target exists", fuzzWorkflowPath, name)
		}
	}
}

// TestFuzzWorkflowStaysOffThePRPath — کار زمان‌دار باید زمان‌بندی‌شده بماند
// (و دستی قابل اجرا باشد)، وگرنه هر PR کند می‌شود یا هرگز اجرا نمی‌شود.
func TestFuzzWorkflowStaysOffThePRPath(t *testing.T) {
	raw, err := os.ReadFile(fuzzWorkflowPath)
	if err != nil {
		t.Fatalf("%s: %v", fuzzWorkflowPath, err)
	}
	s := string(raw)

	for _, want := range []string{"schedule:", "cron:", "workflow_dispatch:", "-fuzztime", "matrix.target"} {
		if !strings.Contains(s, want) {
			t.Fatalf("%s must keep %q", fuzzWorkflowPath, want)
		}
	}
	// تریگر push/PR مسیر سریع را کند می‌کند؛ این workflow فقط زمان‌بندی‌شده است.
	for _, unwanted := range []string{"pull_request", "  push:"} {
		if strings.Contains(s, unwanted) {
			t.Fatalf("%s must not subscribe to %q; fuzzing belongs to the scheduled run", fuzzWorkflowPath, unwanted)
		}
	}
	// شکست fuzz باید قرمز شود، نه بی‌صدا (همان قاعدهٔ ci.yml).
	for i, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.Contains(line, "continue-on-error") {
			t.Fatalf("%s line %d: remove continue-on-error so a fuzz failure is never silent", fuzzWorkflowPath, i+1)
		}
	}
	// کورپس شکست‌خورده باید artifact شود، وگرنه یک شکست شبانه بازتولیدشدنی نیست.
	if !strings.Contains(s, "actions/upload-artifact@v6.0.0") || !strings.Contains(s, "if: failure()") {
		t.Fatalf("%s must upload the failing corpus with actions/upload-artifact on failure", fuzzWorkflowPath)
	}
	for _, want := range []string{"testdata/fuzz/${{ matrix.target }}", ".fuzz-gocache/fuzz/${{ matrix.target }}"} {
		if !strings.Contains(s, want) {
			t.Fatalf("%s must include %q in the uploaded corpus", fuzzWorkflowPath, want)
		}
	}
}
