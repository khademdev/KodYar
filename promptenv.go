// promptenv.go — ساخت جمله‌های «محیط اجرا» برای پرامپت ایجنت از وضعیت واقعی.
//
// چرا: پرامپت قبلاً رشته‌ی ثابت «run_command is NOT sandboxed» داشت، در حالی
// که سندباکس به‌طور پیش‌فرض روشن است. مدل با متنِ نادرست، ریسک دستورها را
// اشتباه می‌سنجید. این فایل تنها منبع ساخت این جمله‌هاست: وضعیت سوییچ
// (sandboxEnabledLocked)، اجازه‌ی شبکه و وجود پیاده‌سازی برای همان سیستم‌عامل.
package main

import (
	"runtime"
	"sort"
	"strings"
)

// promptRuntimeState وضعیت واقعی‌ای است که پرامپت باید توصیفش کند.
type promptRuntimeState struct {
	GOOS             string   // runtime.GOOS یا سیستم‌عاملِ شبیه‌سازی‌شده در تست
	SandboxAvailable bool     // پیاده‌سازی سندباکس برای این سیستم‌عامل وجود دارد
	SandboxEnabled   bool     // سوییچ سندباکس روشن است (sandboxEnabledLocked)
	NetworkAllowed   bool     // سندباکس اجازه‌ی شبکه می‌دهد
	ExtraTools       []string // نام ابزارهای سفارشی/MCP که به مدل معرفی می‌شوند
	// ResponseLanguage زبان پاسخ قابل‌نمایش (کد ISO؛ پیش‌فرض "fa" = فارسی).
	ResponseLanguage string
}

// sandboxSupportedForOS آیا برای این سیستم‌عامل پیاده‌سازی سندباکس وجود دارد؟
// (sandbox_windows.go = AppContainer، sandbox_linux.go = bubblewrap؛ بقیه = هیچ)
func sandboxSupportedForOS(goos string) bool {
	return goos == "windows" || goos == "linux"
}

// promptRuntimeForOS وضعیت پیش‌فرضِ یک سیستم‌عامل: سندباکس روشن و شبکه مجاز —
// همان پیش‌فرض محصول. مسیر واقعی برنامه وضعیت را از تنظیمات می‌سازد.
func promptRuntimeForOS(goos string) promptRuntimeState {
	avail := sandboxSupportedForOS(goos)
	return promptRuntimeState{
		GOOS:             goos,
		SandboxAvailable: avail,
		SandboxEnabled:   avail,
		NetworkAllowed:   true,
		ResponseLanguage: "fa",
	}
}

// promptRuntimeForSettings وضعیت واقعی را از تنظیمات می‌سازد. باید با a.mu
// نگه داشته شود (مثل sandboxEnabledLocked).
func promptRuntimeForSettings(goos string, s *Settings) promptRuntimeState {
	st := promptRuntimeState{GOOS: goos, SandboxAvailable: sandboxSupportedForOS(goos)}
	st.SandboxEnabled = sandboxEnabledLocked(s)
	st.NetworkAllowed = !(s != nil && s.SandboxNoNetwork)
	return st
}

// sandboxPromptSentence جمله‌ی «ابزار دستور چگونه ایزوله می‌شود» را از وضعیت
// واقعی می‌سازد — همان چیزی که در rule ۳ پرامپت می‌نشیند.
func (st promptRuntimeState) sandboxPromptSentence() string {
	if !st.SandboxAvailable {
		return "This operating system has no command sandbox implementation, so run_command is permission-gated but NOT sandboxed: a command can touch the whole machine"
	}
	if !st.SandboxEnabled {
		return "The command sandbox is OFF in settings, so run_command is permission-gated but NOT sandboxed: a command can touch the whole machine"
	}
	net := "network access is allowed"
	if !st.NetworkAllowed {
		net = "sandboxed processes have NO network access"
	}
	switch st.GOOS {
	case "windows":
		return "run_command runs inside an OS sandbox (Windows AppContainer): it may read and write the workspace and its sandbox temp/cache folders, the rest of the user profile is inaccessible, and " + net +
			". Git commands and single read-only cygpath calls are the documented exception and run outside the sandbox"
	case "linux":
		return "run_command runs inside an OS sandbox (bubblewrap): the filesystem is read-only except the workspace and an isolated temp home, and " + net +
			"; if bubblewrap is not installed the command is refused instead of running unsandboxed"
	default:
		return "run_command runs inside an OS sandbox: only the workspace and a sandbox temp home are writable, and " + net
	}
}

// availableToolsSentence فهرست «Available tools» را از رجیستری واقعی می‌سازد:
// ابزارهای داخلی (agentToolDefs) + ابزارهای سفارشی/MCP که همان نوبت به مدل
// معرفی می‌شوند. هیچ نامی در این تابع دستی نوشته نمی‌شود.
func availableToolsSentence(extra []string) string {
	seen := map[string]bool{}
	var names []string
	add := func(n string) {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		names = append(names, n)
	}
	for _, d := range agentToolDefs() {
		add(d.Function.Name)
	}
	for _, n := range extra {
		add(n)
	}
	sort.Strings(names)
	return "Available tools: " + strings.Join(names, ", ") + ".\n\n"
}

// subagentToolsSentence فهرست ابزارهای زیرایجنت را از همان رجیستری می‌سازد
// (subagentToolDefs) — تنها استثنای مستند: run_command فقط برای راستی‌آزمایی.
func subagentToolsSentence() string {
	var names []string
	for _, d := range subagentToolDefs() {
		n := d.Function.Name
		if n == "run_command" {
			n += " (verification only)"
		}
		names = append(names, n)
	}
	return "Available tools: " + strings.Join(names, ", ") + "."
}

// agentSystemPromptForSettingsLocked پرامپت واقعی برنامه برای همین نوبت:
// وضعیت سندباکس/شبکه از تنظیمات و فهرست ابزارها از رجیستری (شامل ابزارهای
// سفارشی و MCP کش‌شده). باید با a.mu نگه داشته شود و هیچ I/O/exec نمی‌کند.
func (a *App) agentSystemPromptForSettingsLocked(workspace string) string {
	st := promptRuntimeForSettings(runtime.GOOS, a.settings)
	if a.settings != nil {
		// زبان پاسخ (responselanguage.go) — مقدار خام؛ نرمال‌سازی داخل
		// languageName انجام می‌شود.
		st.ResponseLanguage = a.settings.ResponseLanguage
	}
	st.ExtraTools = a.promptExtraToolsLocked()
	return agentSystemPromptForRuntime(workspace, st)
}

// promptToolDefsLocked تعریف کامل ابزارهای سفارشی و MCP (کش‌شده) را برمی‌گرداند
// — برای کاتالوگ پروتکل متنی (فاز ۳) که علاوه بر نام به توضیح و شما نیاز دارد.
// بدون I/O و بدون شروع سرور؛ باید با a.mu نگه داشته شود (a.mu → a.mcp.mu).
func (a *App) promptToolDefsLocked() []toolDef {
	if a == nil || a.settings == nil {
		return nil
	}
	defs := customToolDefs(a.settings.CustomTools)
	if len(a.settings.MCPServers) == 0 {
		return defs
	}
	a.initMCPManager()
	for _, cfg := range a.settings.MCPServers {
		if !cfg.Enabled {
			continue
		}
		c := a.mcp.client(cfg.Name)
		if c == nil {
			continue
		}
		for _, t := range c.cachedTools() {
			defs = append(defs, mcpExposeTool(cfg.Name, t, mcpToolFullName(cfg.Name, t.Name)))
		}
	}
	return defs
}

// promptExtraToolsLocked نام ابزارهای سفارشی و MCP (کش‌شده) را برای پرامپت
// جمع می‌کند — بدون I/O و بدون شروع سرور (متصل‌نشده‌ها نامی ندارند). باید با a.mu نگه داشته شود
// (ترتیب قفل مجاز: a.mu → a.mcp.mu → client.toolsMu).
func (a *App) promptExtraToolsLocked() []string {
	if a == nil || a.settings == nil {
		return nil
	}
	var names []string
	for _, d := range customToolDefs(a.settings.CustomTools) {
		names = append(names, d.Function.Name)
	}
	// پیکربندی‌ها مستقیم از تنظیمات خوانده می‌شوند (نه mcpEnabledConfigs که
	// خودش a.mu می‌گیرد) — این تابع با a.mu در دست صدا زده می‌شود.
	if len(a.settings.MCPServers) == 0 {
		return names
	}
	a.initMCPManager()
	for _, cfg := range a.settings.MCPServers {
		if !cfg.Enabled {
			continue
		}
		c := a.mcp.client(cfg.Name)
		if c == nil {
			continue
		}
		for _, t := range c.cachedTools() {
			names = append(names, mcpToolFullName(cfg.Name, t.Name))
		}
	}
	return names
}
