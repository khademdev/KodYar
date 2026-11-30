// toolschema.go — اعتبارسنجی و پاک‌سازی شمای ابزار پیش از ارسال.
//
// چرا: سرویس‌دهنده‌های سخت‌گیر کل درخواست ایجنت را با ۴۰۰ رد می‌کنند اگر یکی
// از شمای‌ها کوچک‌ترین نقصی داشته باشد — `"properties":null`، آرایهٔ بدون
// `items`، `required` که به فیلد ناموجود اشاره می‌کند، کلیدواژهٔ ناشناخته یا
// `$ref` حل‌نشده. شمای ابزار از سه منبع می‌آید که هیچ‌کدام کاملاً در کنترل ما
// نیست: تعریف‌های خودمان، ابزار سفارشی کاربر و شمای `inputSchema` سرور MCP.
//
// راه‌حل: یک دروازهٔ واحد پیش از ساخت درخواست (prepareToolsForRequest) که هر
// تعریف را با JSON Schema مجازِ API هم‌خوان می‌کند: نام معتبر و یکتا، شمای
// نوع‌دار، properties/required هرگز null، کلیدواژه‌های پشتیبانی‌شده، عمق و
// اندازهٔ محدود. هر اصلاح/حذف به‌صورت انگلیسی در errors.log ثبت می‌شود تا
// رفتار بی‌صدا نباشد. مسیر اجرا و اعتبارسنجی آرگومان‌ها دست‌نخورده است؛ این
// لایه فقط چیزی را که به مدل معرفی می‌شود اصلاح می‌کند.
package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	// toolSchemaMaxDepth ژرفای مجاز تودرتویی شمای آرگومان‌ها.
	toolSchemaMaxDepth = 8
	// toolSchemaMaxProps سقف تعداد فیلدهای یک شمای آبجکت.
	toolSchemaMaxProps = 200
	// toolSchemaMaxBytes سقف اندازهٔ سریال‌شدهٔ یک شمای آرگومان.
	toolSchemaMaxBytes = 64 * 1024
	// toolNameMaxLen سقف طول نام ابزار در هر دو API.
	toolNameMaxLen = 64
	// toolDescriptionMaxRune سقف طول توضیح ابزار (رو به مدل).
	toolDescriptionMaxRune = 1024
)

// toolSchemaAllowedKeywords کلیدواژه‌های JSON Schema که هر دو آداپتور
// (OpenAI-compatible و Anthropic Messages) می‌پذیرند. هر کلید دیگری — از جمله
// `$schema`, `$id`, `$defs`, `$ref` و `strict` — پیش از ارسال حذف می‌شود؛
// `$ref` حل‌نشده یکی از رایج‌ترین علت‌های ۴۰۰ شمای ابزار است.
var toolSchemaAllowedKeywords = map[string]bool{
	"type": true, "properties": true, "required": true, "items": true,
	"additionalProperties": true,
	"enum":                 true, "const": true, "default": true, "examples": true,
	"description": true, "title": true, "format": true,
	"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true,
	"multipleOf": true, "minLength": true, "maxLength": true, "pattern": true,
	"minItems": true, "maxItems": true, "uniqueItems": true,
	"minProperties": true, "maxProperties": true,
	"anyOf": true, "oneOf": true, "allOf": true, "not": true,
	"deprecated": true, "readOnly": true, "writeOnly": true,
}

// toolSchemaTypes نوع‌های مجاز JSON Schema (همان مجموعه‌ای که OpenAI و
// Anthropic قبول می‌کنند).
var toolSchemaTypes = map[string]bool{
	"string": true, "number": true, "integer": true,
	"boolean": true, "array": true, "object": true, "null": true,
}

// toolSchemaIssue یک اصلاح یا حذف که پیش از ارسال انجام شد (انگلیسی، برای
// errors.log). Dropped یعنی تعریف ابزار اصلاً فرستاده نشد.
type toolSchemaIssue struct {
	Tool    string
	Detail  string
	Dropped bool
}

func (i toolSchemaIssue) String() string {
	if i.Dropped {
		return "dropped tool " + strconv.Quote(i.Tool) + " before send: " + i.Detail
	}
	return "sanitized tool schema " + strconv.Quote(i.Tool) + ": " + i.Detail
}

// prepareToolsForRequest شمای همهٔ تعریف‌ها را پیش از ارسال اعتبارسنجی و پاک
// می‌کند. تعریف‌های نامعتبر (نام خالی/غیرمجاز/تکراری) حذف می‌شوند تا یک ابزار
// خراب کل درخواست ایجنت را ۴۰۰ نکند؛ بقیه اصلاح و حفظ می‌شوند. ترتیب ابزارها
// حفظ می‌شود (کش پرامپت و فهرست پرامپت به آن وابسته‌اند).
func prepareToolsForRequest(tools []toolDef) ([]toolDef, []toolSchemaIssue) {
	if len(tools) == 0 {
		return tools, nil
	}
	out := make([]toolDef, 0, len(tools))
	seen := make(map[string]bool, len(tools))
	var issues []toolSchemaIssue
	for _, def := range tools {
		name := strings.TrimSpace(def.Function.Name)
		if name == "" {
			issues = append(issues, toolSchemaIssue{Tool: def.Function.Name, Detail: "empty tool name", Dropped: true})
			continue
		}
		if !validToolName(name) {
			issues = append(issues, toolSchemaIssue{Tool: name, Detail: fmt.Sprintf("name must be 1-%d characters of [A-Za-z0-9_-]", toolNameMaxLen), Dropped: true})
			continue
		}
		if seen[name] {
			issues = append(issues, toolSchemaIssue{Tool: name, Detail: "duplicate tool name (the first definition is kept)", Dropped: true})
			continue
		}
		seen[name] = true

		def.Function.Name = name
		if def.Type == "" {
			def.Type = "function"
		}
		def.Function.Description = sanitizeToolDescription(name, def.Function.Description)
		params, paramIssues := sanitizeToolParameters(def.Function.Parameters)
		def.Function.Parameters = params
		for _, d := range paramIssues {
			issues = append(issues, toolSchemaIssue{Tool: name, Detail: d})
		}
		out = append(out, def)
	}
	return out, issues
}

// validToolName نام ابزار را با قید هر دو API می‌سنجد
// (`^[A-Za-z0-9_-]{1,64}$`).
func validToolName(name string) bool {
	if name == "" || len(name) > toolNameMaxLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// sanitizeToolDescription توضیح خالی را با نام ابزار پر می‌کند و طولش را
// محدود می‌کند (توضیح خالی برای مدل بی‌معناست).
func sanitizeToolDescription(name, desc string) string {
	desc = strings.TrimSpace(desc)
	if desc == "" {
		desc = name
	}
	if r := []rune(desc); len(r) > toolDescriptionMaxRune {
		desc = string(r[:toolDescriptionMaxRune-1]) + "…"
	}
	return desc
}

// sanitizeToolParameters یک شمای آرگومان را به آبجکت معتبر تبدیل می‌کند.
// خروجی همیشه `{"type":"object","properties":{…},"required":[…]}` است و هرگز
// مقدار null در آن نیست.
func sanitizeToolParameters(raw interface{}) (map[string]interface{}, []string) {
	var issues []string
	schema, ok := schemaToMap(raw)
	if !ok {
		if raw != nil {
			issues = append(issues, "parameters was not a JSON object; replaced with an empty object schema")
		}
		return emptyToolObjectSchema(), issues
	}
	schema = sanitizeSchemaMap(schema, 0, "parameters", &issues)
	if t, _ := schema["type"].(string); t != "object" {
		if t != "" {
			issues = append(issues, "parameters.type was "+strconv.Quote(t)+`; forced to "object"`)
		}
		schema["type"] = "object"
	}
	if props, ok := schema["properties"].(map[string]interface{}); !ok || props == nil {
		schema["properties"] = map[string]interface{}{}
	}
	if req, ok := schema["required"].([]string); !ok || req == nil {
		schema["required"] = []string{}
	}
	// آخرین سد: JSON معتبر و زیر سقف حجم.
	return trimToolSchemaToSize(schema, &issues), issues
}

// sanitizeSchemaMap شمای یک گره را بازگشتی پاک می‌کند: کلیدواژه‌های ناشناخته،
// نوع نامعتبر، enum خالی، آرایهٔ بدون items، required ناموجود و تودرتویی
// بیش‌ازحد. نقشه درجا اصلاح می‌شود (همهٔ شمای‌ها در هر نوبت تازه ساخته
// می‌شوند) و برگردانده می‌شود.
func sanitizeSchemaMap(schema map[string]interface{}, depth int, where string, issues *[]string) map[string]interface{} {
	if schema == nil {
		return map[string]interface{}{"type": "string"}
	}
	if depth > toolSchemaMaxDepth {
		*issues = append(*issues, where+": nested deeper than "+strconv.Itoa(toolSchemaMaxDepth)+" levels; replaced with a string")
		return map[string]interface{}{"type": "string"}
	}
	for k := range schema {
		if !toolSchemaAllowedKeywords[k] {
			*issues = append(*issues, where+": unsupported keyword "+strconv.Quote(k)+" removed")
			delete(schema, k)
		}
	}

	if v, ok := schema["enum"]; ok {
		arr, isArr := schemaEnumValues(v)
		if !isArr || len(arr) == 0 {
			*issues = append(*issues, where+": enum was empty or not an array; removed")
			delete(schema, "enum")
		} else {
			schema["enum"] = arr
		}
	}

	typ := ""
	if rawType, ok := schema["type"]; ok {
		typ = sanitizeSchemaType(rawType, where, issues)
		schema["type"] = typ
	} else if !hasSchemaShapeKeyword(schema) {
		// بدون type و بدون enum/const/anyOf… یک فیلد بی‌معناست؛ رشته فرض می‌شود.
		typ = "string"
		schema["type"] = typ
	}

	switch typ {
	case "array":
		if it, ok := schema["items"]; ok {
			if m, isMap := schemaToMap(it); isMap {
				schema["items"] = sanitizeSchemaMap(m, depth+1, where+".items", issues)
			} else {
				*issues = append(*issues, where+": array items were not a schema object; replaced with a string")
				schema["items"] = map[string]interface{}{"type": "string"}
			}
		} else {
			*issues = append(*issues, where+`: array had no "items"; added {"type":"string"}`)
			schema["items"] = map[string]interface{}{"type": "string"}
		}
	case "object":
		props := map[string]interface{}{}
		if pv, ok := schema["properties"]; ok {
			pm, isMap := schemaToMap(pv)
			if !isMap {
				*issues = append(*issues, where+`: "properties" was not an object; replaced with {}`)
			} else {
				names := make([]string, 0, len(pm))
				for n := range pm {
					names = append(names, n)
				}
				sort.Strings(names) // برش قطعی
				for _, n := range names {
					if len(props) >= toolSchemaMaxProps {
						*issues = append(*issues, where+": more than "+strconv.Itoa(toolSchemaMaxProps)+" properties; the extras were removed")
						break
					}
					child, isMap := schemaToMap(pm[n])
					if !isMap {
						*issues = append(*issues, where+".properties."+n+": was not a schema object; replaced with a string")
						props[n] = map[string]interface{}{"type": "string"}
						continue
					}
					props[n] = sanitizeSchemaMap(child, depth+1, where+".properties."+n, issues)
				}
			}
		}
		schema["properties"] = props
		schema["required"] = sanitizeRequired(schema["required"], props, where, issues)
		if ap, ok := schema["additionalProperties"]; ok {
			if _, isBool := ap.(bool); !isBool {
				if m, isMap := schemaToMap(ap); isMap {
					schema["additionalProperties"] = sanitizeSchemaMap(m, depth+1, where+".additionalProperties", issues)
				} else {
					*issues = append(*issues, where+`: "additionalProperties" was not a boolean or schema; removed`)
					delete(schema, "additionalProperties")
				}
			}
		}
	}

	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		v, ok := schema[key]
		if !ok {
			continue
		}
		arr, isArr := v.([]interface{})
		if !isArr || len(arr) == 0 {
			*issues = append(*issues, where+"."+key+": was empty or not an array; removed")
			delete(schema, key)
			continue
		}
		out := make([]interface{}, 0, len(arr))
		for idx, it := range arr {
			m, isMap := schemaToMap(it)
			if !isMap {
				*issues = append(*issues, where+"."+key+"["+strconv.Itoa(idx)+"]: was not a schema object; skipped")
				continue
			}
			out = append(out, sanitizeSchemaMap(m, depth+1, where+"."+key+"["+strconv.Itoa(idx)+"]", issues))
		}
		if len(out) == 0 {
			delete(schema, key)
		} else {
			schema[key] = out
		}
	}
	return schema
}

// schemaEnumValues enum را می‌پذیرد، چه از JSON آمده باشد ([]interface{}) چه
// دستی در کد ساخته شده باشد ([]string — مثل شمای todo_write).
func schemaEnumValues(v interface{}) ([]interface{}, bool) {
	switch t := v.(type) {
	case []interface{}:
		return t, len(t) > 0
	case []string:
		if len(t) == 0 {
			return nil, false
		}
		out := make([]interface{}, 0, len(t))
		for _, s := range t {
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// sanitizeSchemaType نوع را به یکی از نوع‌های مجاز تبدیل می‌کند؛ اتحاد نوع‌ها
// (آرایه) به اولین نوع مجاز کاهش می‌یابد و نوع ناشناخته رشته می‌شود.
func sanitizeSchemaType(raw interface{}, where string, issues *[]string) string {
	switch t := raw.(type) {
	case string:
		if toolSchemaTypes[t] {
			return t
		}
		*issues = append(*issues, where+": unknown type "+strconv.Quote(t)+`; replaced with "string"`)
		return "string"
	case []interface{}:
		for _, it := range t {
			if s, ok := it.(string); ok && toolSchemaTypes[s] && s != "null" {
				return s
			}
		}
		*issues = append(*issues, where+`: union type had no usable entry; replaced with "string"`)
		return "string"
	}
	*issues = append(*issues, where+`: "type" was not a string; replaced with "string"`)
	return "string"
}

// sanitizeRequired فهرست فیلدهای الزامی را به رشته‌های یکتا و موجود در
// properties محدود می‌کند — `required` که به فیلد تعریف‌نشده اشاره کند یکی از
// رایج‌ترین خطاهای ۴۰۰ است.
func sanitizeRequired(raw interface{}, props map[string]interface{}, where string, issues *[]string) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		if _, ok := props[name]; !ok {
			*issues = append(*issues, where+`: required listed undefined property `+strconv.Quote(name)+"; removed")
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	switch t := raw.(type) {
	case nil:
		return out
	case []string:
		names := append([]string(nil), t...)
		sort.Strings(names)
		for _, n := range names {
			add(n)
		}
	case []interface{}:
		for _, it := range t {
			if s, ok := coerceString(it); ok {
				add(s)
			} else {
				*issues = append(*issues, where+": required contained a non-string entry; removed")
			}
		}
	default:
		*issues = append(*issues, where+`: "required" was not an array of strings; replaced with []`)
	}
	return out
}

// trimToolSchemaToSize تضمین می‌کند شمای نهایی JSON-سریال‌شدنی و زیر سقف حجم
// است؛ در صورت عبور از سقف، فیلدهای غیرالزامی (و سپس الزامی) از آخر حذف
// می‌شوند تا شمای کوچک معتبر باقی بماند.
func trimToolSchemaToSize(schema map[string]interface{}, issues *[]string) map[string]interface{} {
	b, err := json.Marshal(schema)
	if err != nil {
		*issues = append(*issues, "parameters was not JSON-serializable; replaced with an empty object schema")
		return emptyToolObjectSchema()
	}
	if len(b) <= toolSchemaMaxBytes {
		return schema
	}
	props, ok := schema["properties"].(map[string]interface{})
	if !ok {
		*issues = append(*issues, "parameters exceeded the byte cap; replaced with an empty object schema")
		return emptyToolObjectSchema()
	}
	req, _ := schema["required"].([]string)
	required := make(map[string]bool, len(req))
	for _, n := range req {
		required[n] = true
	}
	names := make([]string, 0, len(props))
	for n := range props {
		names = append(names, n)
	}
	sort.Strings(names)
	order := make([]string, 0, len(names))
	for _, n := range names {
		if !required[n] {
			order = append(order, n)
		}
	}
	order = append(order, req...)
	dropped := 0
	for _, n := range order {
		if _, ok := props[n]; !ok {
			continue
		}
		delete(props, n)
		dropped++
		kept := make([]string, 0, len(req))
		for _, r := range req {
			if r != n {
				kept = append(kept, r)
			}
		}
		req = kept
		schema["properties"] = props
		schema["required"] = kept
		if b, err := json.Marshal(schema); err == nil && len(b) <= toolSchemaMaxBytes {
			*issues = append(*issues, fmt.Sprintf("parameters exceeded the %d-byte cap; %d properties were removed", toolSchemaMaxBytes, dropped))
			return schema
		}
	}
	*issues = append(*issues, "parameters exceeded the byte cap even after trimming; replaced with an empty object schema")
	return emptyToolObjectSchema()
}

// hasSchemaShapeKeyword آیا شمای بدون type با کلیدواژه‌ای دیگر شکل دارد؟
func hasSchemaShapeKeyword(schema map[string]interface{}) bool {
	for _, k := range []string{"enum", "const", "anyOf", "oneOf", "allOf"} {
		if _, ok := schema[k]; ok {
			return true
		}
	}
	return false
}

// schemaToMap مقدار شمای خام را به نقشه تبدیل می‌کند (نقشه، JSON خام یا رشتهٔ
// JSON). شمای سفارشی کاربر و MCP هر سه شکل را تولید می‌کنند.
func schemaToMap(v interface{}) (map[string]interface{}, bool) {
	switch t := v.(type) {
	case map[string]interface{}:
		return t, t != nil
	case json.RawMessage:
		return rawSchemaToMap(t)
	case []byte:
		return rawSchemaToMap(t)
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return nil, false
		}
		return rawSchemaToMap([]byte(s))
	}
	return nil, false
}

func rawSchemaToMap(raw []byte) (map[string]interface{}, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

// emptyToolObjectSchema شمای خنثی و معتبر: آبجکت بدون فیلد.
func emptyToolObjectSchema() map[string]interface{} {
	return map[string]interface{}{
		"type":       "object",
		"properties": map[string]interface{}{},
		"required":   []string{},
	}
}
