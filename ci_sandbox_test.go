//go:build windows

package main

// تست پیکربندی CI: وعدهٔ امنیتی سندباکس فقط وقتی معنا دارد که مجوز NUL در
// همان job اجباری اجرا شود و تست‌ها هم به‌جای skip، شکست بدهند. اگر کسی
// `continue-on-error` را برگرداند یا env را بردارد، همین تست قرمز می‌شود.

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// actionVersion نسخهٔ یک ref مثل `v6.2.0` را به [major, minor, patch] تبدیل
// می‌کند؛ ref نامعتبر همه صفر می‌شود تا هر حداقلی را رد کند.
func actionVersion(ref string) [3]int {
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "v")
	var out [3]int
	for i, part := range strings.SplitN(ref, ".", 3) {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return [3]int{}
		}
		out[i] = n
	}
	return out
}

// versionLess آیا نسخهٔ a کوچک‌تر از b است؟
func versionLess(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// node24Actions اولین نسخه‌ای از هر اکشن که خودش runtimeِ node24 را هدف
// می‌گیرد. اکشن‌های node20 با هشدار «Node.js 20 is deprecated» مجبور به اجرا
// روی Node 24 می‌شوند و با حذف node20 از رانرها از کار می‌افتند. شمارهٔ major
// بالا کافی نیست: setup-go@v6.0.0 هنوز در action.yml خودش node20 اعلام
// می‌کرد و فقط v6.2.0 روی node24 رفت.
var node24Actions = []struct {
	action string
	min    [3]int
}{
	{"actions/setup-node@", [3]int{5, 0, 0}},
	{"actions/cache@", [3]int{5, 0, 0}},
	{"actions/setup-go@", [3]int{6, 2, 0}},
	{"actions/upload-artifact@", [3]int{6, 0, 0}},
}

func TestCISandboxNulGrantIsEnforced(t *testing.T) {
	data, err := os.ReadFile(".github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("ci.yml: %v", err)
	}
	s := string(data)

	if !strings.Contains(s, "grant-sandbox-nul.ps1") {
		t.Fatal("ci.yml must run scripts/grant-sandbox-nul.ps1 on the Windows runner")
	}

	// ادامه‌دادنِ بی‌صدا روی همان مرحله ممنوع است: grant باید یا موفق شود یا
	// job را قرمز کند.
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "grant-sandbox-nul.ps1") {
			continue
		}
		for j := i; j >= 0 && j > i-8; j-- {
			if strings.Contains(lines[j], "continue-on-error") {
				t.Fatalf("ci.yml line %d: the NUL grant step must not be continue-on-error", j+1)
			}
		}
	}

	// تست‌ها باید بدانند مجوز وعده داده شده تا skip محیطی به شکست تبدیل شود.
	if n := strings.Count(s, "KODYAR_EXPECT_NUL_GRANTED"); n < 2 {
		t.Fatalf("ci.yml must set KODYAR_EXPECT_NUL_GRANTED for the test and proof steps (found %d)", n)
	}
}

// TestBrowserSmokeInstallsFromLockfile — job اجباری browser-smoke باید با
// `npm ci` از lockfileِ کامیت‌شده نصب کند (نه `npm install` شناور) و کش npm
// را روی همان lockfile کلید بزند؛ وگرنه نسخه‌ی شناور وابستگی می‌تواند این
// job بلاک‌کننده را بی‌دلیل قرمز کند.
func TestBrowserSmokeInstallsFromLockfile(t *testing.T) {
	data, err := os.ReadFile(".github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("ci.yml: %v", err)
	}
	s := string(data)

	// خط‌محور: کامنت‌های YAML که به این فرمان‌ها اشاره می‌کنند، تنظیم واقعی نیستند.
	var usesCleanInstall, usesPlainInstall bool
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.Contains(line, "npm ci") {
			usesCleanInstall = true
		}
		if strings.Contains(line, "npm install") {
			usesPlainInstall = true
		}
	}
	if !usesCleanInstall {
		t.Fatal("ci.yml must install the browser-smoke dependencies with `npm ci`")
	}
	if usesPlainInstall {
		t.Fatal("ci.yml must not use `npm install` for the smoke dependencies; it ignores the lockfile")
	}
	if !strings.Contains(s, "cache-dependency-path: frontend/tests/package-lock.json") {
		t.Fatal("ci.yml must key the npm cache on frontend/tests/package-lock.json")
	}
	// مرورگر کرومیوم (~۱۰۰MB) باید کش شود و کلیدش به نسخهٔ Playwright گره
	// بخورد، وگرنه هر push دوباره دانلود می‌کند یا کش کهنه استفاده می‌شود.
	if !strings.Contains(s, "path: ~/.cache/ms-playwright") {
		t.Fatal("ci.yml must cache ~/.cache/ms-playwright for the smoke job")
	}
	if !strings.Contains(s, "steps.playwright.outputs.version") {
		t.Fatal("the ms-playwright cache key must include the resolved Playwright version")
	}
	lock, err := os.ReadFile("frontend/tests/package-lock.json")
	if err != nil {
		t.Fatalf("committed lockfile for the smoke tests is missing: %v", err)
	}
	// npm روی ویندوز ورودی وابستگی اختیاری macOS (fsevents) را از lockfile
	// حذف می‌کند و بعد `npm ci` با «Missing: fsevents@ from lock file» قرمز
	// می‌شود؛ پس وجود همان ورودی هم جزء قرارداد است.
	if !strings.Contains(string(lock), "\"node_modules/fsevents\"") {
		t.Fatal("frontend/tests/package-lock.json must keep the node_modules/fsevents entry or `npm ci` fails")
	}
}

// TestCIUsesNode24ActionRuntimes — هر دو workflow باید اکشن‌ها را روی نسخه‌ای
// پین کنند که خودش node24 را هدف می‌گیرد؛ نسخه‌های node20 باعث هشدار در هر
// ران می‌شدند.
// TestSmokeLockfileFseventsIsDeterministic — ورودی fsevents نباید دستی نگه
// داشته شود: وقتی به‌عنوان optionalDependency در package.json اعلام شود، npm
// خودش آن را در هر بازسازی lockfile (حتی روی ویندوز) می‌نویسد و `npm ci`
// هرگز با «Missing: fsevents@ from lock file» شکست نمی‌خورد.
func TestSmokeLockfileFseventsIsDeterministic(t *testing.T) {
	var pkg struct {
		OptionalDependencies map[string]string `json:"optionalDependencies"`
	}
	pkgData, err := os.ReadFile("frontend/tests/package.json")
	if err != nil {
		t.Fatalf("package.json: %v", err)
	}
	if err := json.Unmarshal(pkgData, &pkg); err != nil {
		t.Fatalf("package.json: %v", err)
	}
	if got := pkg.OptionalDependencies["fsevents"]; got != "2.3.2" {
		t.Fatalf("frontend/tests/package.json must declare fsevents 2.3.2 in optionalDependencies (got %q)", got)
	}

	var lock struct {
		Packages map[string]struct {
			Version      string            `json:"version"`
			Resolved     string            `json:"resolved"`
			Integrity    string            `json:"integrity"`
			OptionalDeps map[string]string `json:"optionalDependencies"`
		} `json:"packages"`
	}
	lockData, err := os.ReadFile("frontend/tests/package-lock.json")
	if err != nil {
		t.Fatalf("package-lock.json: %v", err)
	}
	if err := json.Unmarshal(lockData, &lock); err != nil {
		t.Fatalf("package-lock.json: %v", err)
	}
	root, ok := lock.Packages[""]
	if !ok {
		t.Fatal("lockfile has no root package entry")
	}
	if got := root.OptionalDeps["fsevents"]; got != "2.3.2" {
		t.Fatalf("lockfile root must list fsevents in optionalDependencies (got %q); run `npm install --package-lock-only`", got)
	}
	fs, ok := lock.Packages["node_modules/fsevents"]
	if !ok {
		t.Fatal("lockfile is missing node_modules/fsevents; `npm ci` would fail with «Missing: fsevents@ from lock file»")
	}
	if fs.Version != "2.3.2" || fs.Resolved == "" || fs.Integrity == "" {
		t.Fatalf("fsevents entry must be 2.3.2 with resolved+integrity, got version=%q resolved=%q integrity=%q",
			fs.Version, fs.Resolved, fs.Integrity)
	}
}

func TestCIUsesNode24ActionRuntimes(t *testing.T) {
	// اکشن‌های node20 در هر سه workflow هشدار می‌دادند: CI، انتشار و fuzz.
	for _, path := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml", ".github/workflows/fuzz.yml"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}

		seen := map[string]bool{}
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			// توضیح‌های YAML تنظیم واقعی نیستند.
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			for _, a := range node24Actions {
				if !strings.Contains(trimmed, "uses: "+a.action) {
					continue
				}
				seen[a.action] = true
				ref := strings.TrimSpace(strings.SplitN(trimmed, a.action, 2)[1])
				if versionLess(actionVersion(ref), a.min) {
					t.Fatalf("%s: %s%s targets the deprecated node20 runtime; pin v%d.%d.%d or newer",
						path, a.action, ref, a.min[0], a.min[1], a.min[2])
				}
			}
		}

		// هر فایل فقط اکشن‌هایی را که واقعاً دارد بررسی می‌کند، ولی حذف
		// اکشن‌های حساس باید همین تست را قرمز کند.
		required := []string{"actions/setup-go@"}
		if strings.HasSuffix(path, "ci.yml") {
			required = []string{"actions/setup-node@", "actions/cache@", "actions/setup-go@", "actions/upload-artifact@"}
		}
		for _, action := range required {
			if !seen[action] {
				t.Fatalf("%s no longer uses %s; update this guard if the action was replaced", path, action)
			}
		}
	}
}

// TestCIHasNoSilentSteps — هیچ مرحله یا jobی در CI نباید با continue-on-error
// بی‌صدا شکست بخورد: هر گامی که تست، بیلد یا امنیت را می‌سنجد باید CI را قرمز
// کند. استثنایی وجود ندارد (حتی browser-smoke).
func TestCIHasNoSilentSteps(t *testing.T) {
	data, err := os.ReadFile(".github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("ci.yml: %v", err)
	}
	s := string(data)

	for i, line := range strings.Split(s, "\n") {
		// توضیح‌های YAML که به این کلید اشاره می‌کنند، تنظیم واقعی نیستند.
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.Contains(line, "continue-on-error") {
			t.Fatalf("ci.yml line %d: remove continue-on-error so failures are never silent", i+1)
		}
	}

	// jobهای اجباری نباید حذف شوند.
	for _, gate := range []string{
		"Wails build (windows/amd64)",
		"Browser smoke (frontend)",
	} {
		if !strings.Contains(s, gate) {
			t.Fatalf("ci.yml must keep the %q job as a required gate", gate)
		}
	}
}
