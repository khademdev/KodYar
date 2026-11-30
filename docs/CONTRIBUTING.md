# راهنمای مشارکت در KodYar

این راهنما کوتاه و عملی است: از یک کلون تازه تا اجرای تست‌ها، سندباکس، و دو
کاری که بیشترین تغییر را می‌خواهند (افزودن ابزار و افزودن آداپتر سرویس‌دهنده).

پیش از هر تغییر، [ARCHITECTURE.md](../ARCHITECTURE.md) را بخوانید — به‌ویژه
**ترتیب قفل‌ها** (`a.genMu → a.changes.mu → a.mu → a.mcp.mu`) و قاعدهٔ
«هرگز `a.mu` را روی I/O، exec یا `runtimeEmit` نگه ندار».

## ۱. پیش‌نیازها

- **Go**: نسخهٔ `go.mod` (الان `1.26.x`؛ CI با `1.26.11` اجرا می‌شود).
- **Wails CLI**: همان نسخهٔ `go.mod`:

  ```bash
  go install github.com/wailsapp/wails/v2/cmd/wails@v2.10.1
  ```

- **فرانت‌اند**: پوشهٔ `frontend/dist` در مخزن است و بدون npm ساخته می‌شود؛
  فقط تست دود مرورگری `frontend/tests` به Node 22+ و Playwright نیاز دارد.
- **تست مرورگری** (اختیاری):

  ```bash
  cd frontend/tests && npm ci && npx playwright install chromium && npm test
  ```

- **`-race`** به cgo و یک کامپایلر C نیاز دارد (gcc/clang). روی ویندوز بدون
  gcc این گزینه در دسترس نیست؛ جاب `linux` در CI همین تست را با `-race`
  اجرا می‌کند.

## ۲. ساخت و تست

```bash
gofmt -l .            # باید خالی باشد
go vet ./...
go test -count=1 ./...   # (روی ماشینی با gcc: go test -race -count=1 ./...)
bash build.sh "$(cat VERSION)"   # بستهٔ ویندوز/amd64 در build/bin/KodYar.exe
```

قواعد تغییر:

- هر تغییر رفتار باید تست داشته باشد (جدول‌محور؛ برای شبکه `httptest` فیک —
  هیچ تستی نباید کلید واقعی بخواهد).
- `frontend/dist` مینیفای است: **دست نزنید**؛ فایل خوانای تازه بسازید و از
  `index.html` لود کنید.
- هر متد exported تازهٔ `App` باید در `frontend/wailsjs/go/main/App.js` و
  `App.d.ts` هم بیاید (تست `TestWailsBindingsInSync` آن را می‌گیرد).
- **fuzz تارگت تازه** (`func FuzzX(f *testing.F)`): نامش را به ماتریس
  `.github/workflows/fuzz.yml` هم اضافه کنید؛ `TestFuzzWorkflowCoversEveryFuzzTarget`
  اختلاف را قرمز می‌کند. اجرای محلی یک تارگت:

  ```bash
  go test -run '^$' -fuzz '^FuzzParseTextToolCall$' -fuzztime 30s .
  ```

  ورودی خطادار در `testdata/fuzz/<تارگت>` نوشته می‌شود؛ همان را کامیت کنید تا
  رگرسیون برای همیشه پوشش داشته باشد.
- `CHANGELOG.md` و `ARCHITECTURE.md` را با هر تغییر رفتار به‌روز کنید.

## ۳. سندباکس اجرای دستور

سه لایه دارد: دروازهٔ دسترسی (`permissions.go` / `cmdgate.go`)، تأیید کاربر، و
اجرای ایزوله (`sandbox*.go`).

- پیش‌فرض روشن است؛ شکست راه‌اندازی **fail-closed** است (دستور اجرا نمی‌شود).
- **ویندوز**: AppContainer. `go`/`git` به `\Device\Null` نیاز دارند؛ روی یک
  ماشین تازه (Administrator) یک‌بار اجرا کنید:

  ```powershell
  powershell -ExecutionPolicy Bypass -File scripts\grant-sandbox-nul.ps1
  ```

  این مجوز با هر بوت بازنشانی می‌شود؛ خود برنامه هم آن را در Startup ثبت
  می‌کند. git و `cygpath` تک‌دستورِ فقط‌خواندنی به‌صورت مستند بیرون از
  AppContainer اجرا می‌شوند (محدودیت MSYS).
- **لینوکس**: bubblewrap (`apt install bubblewrap`)؛ نبودنش خطای روشن است.
- خاموش‌کردن سندباکس فقط از تنظیمات/`SetSandbox` و آگاهانه است.

## ۴. افزودن ابزار به ایجنت

۱. تعریف را در `agentToolDefs()` (`agent.go`) اضافه کنید: `Name`، توضیح
   انگلیسی کوتاه و شمای معتبر (`schemaObj`؛ `properties`/`required` هرگز
   `null` نشوند).
۲. مشخصهٔ آرگومان‌ها را در `toolArgSpecs` (`toolguard.go`) بگذارید —
   `TestToolRegistryConsistency` نبودش را می‌گیرد.
۳. تصمیم دسترسی پیش‌فرض را در `toolDefaultDecision` (`permissions.go`) مشخص
   کنید؛ ابزار تغییردهنده هرگز پیش‌فرض `allow` نباشد.
۴. اجرا را در `execToolCtx` (`agent.go`) وصل کنید. اگر فایل می‌نویسد، فقط از
   مسیر `writeFileWithConfirm`/`editFileWithConfirm` بروید (Diff + پشتیبان +
   `changes.json`). اگر شبکه می‌زند، از دروازهٔ موجود (`web_fetch`/SSRF)
   استفاده کنید.
۵. آیکون/برچسب کارت را در `frontend/dist/assets/js/app.js` (نقشهٔ آیکون) هم
   اضافه کنید — تست `TestToolCardMapCoversRegistry` آن را می‌خواند.
۶. تست: واحد + یک سناریوی اجرا با `newTestApp(t)`.

## ۵. افزودن آداپتر سرویس‌دهنده

۱. `providerAdapter` را در `provideradapter.go` پیاده کنید: `Name`،
   `Capabilities`، `Endpoint`، `Headers`، `BuildRequest`، `Decode`.
۲. `Decode` فقط `streamEvent` بفرستد (`content` / `thinking` / `tool` /
   `usage` / `finish` / `modelError`) — هیچ تصمیمی از حلقه (ذخیرهٔ جزئی،
   تلاش مجدد، اجرای ابزار، دروازهٔ دسترسی) در آداپتر نباشد.
۳. `finish_reason` را به همان واژگان داخلی نگاشت کنید (`tool_calls`, `length`,
   `stop`) تا محافظ برش‌خوردگی و doom-loop بدون تغییر کار کند.
۴. انتخاب را در `providerAdapterFor` و `normalizeProviderAPIType` اضافه کنید
   و مقدار را در `Provider.API` نگه دارید (مقدار ناشناخته = خطا، fail-closed).
۵. تست: `httptest` فیک با SSE واقعی همان قالب، شامل استریم ناقص، رویداد خطا و
   آرگومان ابزار خراب؛ و یک تست «بدنهٔ درخواست» برای اطمینان از نگاشت درست.

## ۶. عیب‌یابی

- `errors.log` در پوشهٔ تنظیمات (`%AppData%\KodYar` روی ویندوز؛ با
  `KODYAR_CONFIG_DIR` قابل تغییر) — هرگز راز در آن نوشته نمی‌شود.
- «بستهٔ تشخیصی» از داخل برنامه (`ExportDiagnosticBundle`) لاگ‌ها + تنظیمات
  پاک‌سازی‌شده را در یک zip می‌دهد.
- `chat:notice`های فارسی در UI علت واقعی (فشرده‌سازی، سقف توکن، سکون استریم،
  مدل جایگزین) را می‌گویند؛ همان متن در `errors.log` هم هست.
