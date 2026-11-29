// تست‌های فاز ۱ — پرامپت سیستمی باید با واقعیت یکی باشد:
//
//	۱) جمله‌ی سندباکس از وضعیت واقعی (سوییچ/شبکه/پلتفرم) ساخته شود؛
//	۲) فهرست «Available tools» دقیقاً همان رجیستری ابزارها باشد (و برعکس).
//
// اگر روزی این دو از هم جدا شوند، این تست‌ها قرمز می‌شوند.
package main

import (
	"runtime"
	"strings"
	"testing"
)

// promptListedTools فهرست ابزارهای خط «Available tools» را از پرامپت بیرون
// می‌کشد (نام‌ها با «, » جدا شده‌اند و جمله با «.» تمام می‌شود).
func promptListedTools(t *testing.T, prompt string) []string {
	t.Helper()
	const marker = "Available tools: "
	i := strings.Index(prompt, marker)
	if i < 0 {
		t.Fatalf("prompt has no %q line", marker)
	}
	rest := prompt[i+len(marker):]
	j := strings.Index(rest, ".\n")
	if j < 0 {
		t.Fatalf("prompt tool list is not terminated by a period: %q", firstLine(rest))
	}
	var names []string
	for _, p := range strings.Split(rest[:j], ",") {
		p = strings.TrimSpace(p)
		if k := strings.Index(p, " ("); k >= 0 {
			p = p[:k] // «run_command (verification only)»
		}
		if p != "" {
			names = append(names, p)
		}
	}
	return names
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func TestPromptSandboxSentenceMatchesState(t *testing.T) {
	cases := []struct {
		name     string
		goos     string
		avail    bool
		enabled  bool
		network  bool
		wantAny  []string
		wantNone []string
	}{
		{
			name: "windows sandbox on, network allowed", goos: "windows", avail: true, enabled: true, network: true,
			wantAny: []string{"runs inside an OS sandbox (Windows AppContainer)", "network access is allowed", "Git commands"},
		},
		{
			name: "windows sandbox on, network blocked", goos: "windows", avail: true, enabled: true, network: false,
			wantAny:  []string{"runs inside an OS sandbox (Windows AppContainer)", "NO network"},
			wantNone: []string{"network access is allowed", "NOT sandboxed"},
		},
		{
			name: "windows sandbox off", goos: "windows", avail: true, enabled: false, network: true,
			wantAny:  []string{"sandbox is OFF in settings", "NOT sandboxed"},
			wantNone: []string{"runs inside an OS sandbox"},
		},
		{
			name: "linux sandbox on", goos: "linux", avail: true, enabled: true, network: true,
			wantAny:  []string{"bubblewrap", "read-only except the workspace", "network access is allowed"},
			wantNone: []string{"NOT sandboxed", "AppContainer"},
		},
		{
			name: "linux sandbox off", goos: "linux", avail: true, enabled: false, network: false,
			wantAny:  []string{"sandbox is OFF in settings", "NOT sandboxed"},
			wantNone: []string{"bubblewrap"},
		},
		{
			name: "macOS has no implementation", goos: "darwin", avail: false, enabled: true, network: true,
			wantAny:  []string{"no command sandbox implementation", "NOT sandboxed"},
			wantNone: []string{"runs inside an OS sandbox"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := promptRuntimeState{GOOS: c.goos, SandboxAvailable: c.avail, SandboxEnabled: c.enabled, NetworkAllowed: c.network}
			prompt := agentSystemPromptForRuntime("/ws", st)
			sentence := st.sandboxPromptSentence()
			for _, w := range c.wantAny {
				if !strings.Contains(sentence, w) {
					t.Errorf("sandbox sentence must contain %q, got: %s", w, sentence)
				}
				if !strings.Contains(prompt, w) {
					t.Errorf("prompt must embed the sandbox sentence (%q missing)", w)
				}
			}
			for _, w := range c.wantNone {
				if strings.Contains(sentence, w) {
					t.Errorf("sandbox sentence must not contain %q, got: %s", w, sentence)
				}
			}
			// قانون اصلی: کلمه‌ی «sandboxed» فقط وقتی که سندباکس واقعاً فعال است.
			active := c.avail && c.enabled
			claimsSandboxed := strings.Contains(sentence, "runs inside an OS sandbox")
			if claimsSandboxed != active {
				t.Fatalf("sandboxed claim = %v, but sandbox is effectively active = %v", claimsSandboxed, active)
			}
			if !active && !strings.Contains(sentence, "NOT sandboxed") {
				t.Fatalf("inactive sandbox must be stated plainly: %s", sentence)
			}
		})
	}
}

// TestPromptToolListMatchesRegistry هیچ ابزاری جا نمی‌ماند و هیچ نام اضافه‌ای
// هم در پرامپت نیست: فهرست از agentToolDefs ساخته می‌شود.
func TestPromptToolListMatchesRegistry(t *testing.T) {
	prompt := agentSystemPromptForOS("/ws", "windows")
	listed := map[string]bool{}
	for _, n := range promptListedTools(t, prompt) {
		if listed[n] {
			t.Errorf("tool %q listed twice", n)
		}
		listed[n] = true
	}
	registered := map[string]bool{}
	for _, d := range agentToolDefs() {
		registered[d.Function.Name] = true
		if !listed[d.Function.Name] {
			t.Errorf("registered tool %q is missing from the prompt", d.Function.Name)
		}
	}
	for n := range listed {
		if !registered[n] {
			t.Errorf("prompt names %q, which is not a registered tool", n)
		}
	}
}

// TestPromptToolListIncludesExtras ابزارهای سفارشی/MCP همان نوبت هم در فهرست
// می‌آیند و باز هم هیچ نامی دستی نیست.
func TestPromptToolListIncludesExtras(t *testing.T) {
	extras := []string{"custom_deploy", mcpToolFullName("fake", "echo"), "custom_deploy"} // تکراری عمدی
	st := promptRuntimeForOS("windows")
	st.ExtraTools = extras
	prompt := agentSystemPromptForRuntime("/ws", st)

	listed := map[string]bool{}
	for _, n := range promptListedTools(t, prompt) {
		listed[n] = true
	}
	for _, n := range []string{"custom_deploy", mcpToolFullName("fake", "echo")} {
		if !listed[n] {
			t.Errorf("extra tool %q must be listed", n)
		}
	}
	want := len(agentToolDefs()) + 2 // دو نام یکتا از سه ورودی
	if len(listed) != want {
		t.Fatalf("listed %d tools, want %d (built-in + unique extras)", len(listed), want)
	}
}

// TestSubagentPromptToolListMatchesRegistry فهرست زیرایجنت هم از رجیستری
// ساخته می‌شود (با نشانه‌ی «verification only» روی run_command).
func TestSubagentPromptToolListMatchesRegistry(t *testing.T) {
	prompt := subagentSystemPrompt("/ws")
	if !strings.Contains(prompt, "run_command (verification only)") {
		t.Error("sub-agent prompt must mark run_command as verification-only")
	}
	listed := map[string]bool{}
	for _, n := range promptListedTools(t, prompt) {
		listed[n] = true
	}
	for _, d := range subagentToolDefs() {
		if !listed[d.Function.Name] {
			t.Errorf("sub-agent tool %q is missing from its prompt", d.Function.Name)
		}
	}
	if len(listed) != len(subagentToolDefs()) {
		t.Errorf("sub-agent prompt lists %d tools, registry has %d", len(listed), len(subagentToolDefs()))
	}
}

// TestSettingsPromptUsesRealSandboxState مسیر واقعی برنامه (نه فقط تابع
// تستی) وضعیت سوییچ را از تنظیمات می‌خواند.
func TestSettingsPromptUsesRealSandboxState(t *testing.T) {
	a := newTestApp(t)

	a.mu.Lock()
	a.settings.SandboxMode = "off"
	a.settings.SandboxNoNetwork = false
	off := a.agentSystemPromptForSettingsLocked("/ws")
	a.settings.SandboxMode = "on"
	a.settings.SandboxNoNetwork = true
	on := a.agentSystemPromptForSettingsLocked("/ws")
	a.mu.Unlock()

	avail := sandboxSupportedForOS(runtime.GOOS)
	if !avail {
		// مک/پلتفرم بدون پیاده‌سازی: پرامپت باید همین را بگوید.
		if !strings.Contains(off, "no command sandbox implementation") {
			t.Error("prompt must state that this OS has no sandbox implementation")
		}
		return
	}
	if !strings.Contains(off, "NOT sandboxed") {
		t.Error("sandbox off must be reported as NOT sandboxed")
	}
	if strings.Contains(on, "NOT sandboxed") {
		t.Error("sandbox on must never claim the command is not sandboxed")
	}
	if !strings.Contains(on, "runs inside an OS sandbox") {
		t.Error("sandbox on must state the real isolation")
	}
	if !strings.Contains(on, "NO network") {
		t.Error("sandboxed processes with network off must be stated")
	}
}
