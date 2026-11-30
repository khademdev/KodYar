// تست‌های اعتبارسنجی شمای ابزار پیش از ارسال (toolschema.go):
//
//	۱) شمای همهٔ ابزارهای داخلی/زیرایجنت بدون هیچ اصلاحی رد می‌شوند
//	   (دروازه نباید فهرست سالم را دست‌کاری کند) و دومین عبور بی‌اثر است؛
//	۲) نقص‌هایی که سرویس‌دهندهٔ سخت‌گیر را ۴۰۰ می‌کردند اصلاح می‌شوند؛
//	۳) چیزی که واقعاً فرستاده می‌شود هیچ `properties`/`required` تهی (null)
//	   ندارد و همهٔ `type`ها مجازند.
package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestBuiltinToolSchemasPassValidation: دروازه برای شمای سالم باید بی‌اثر باشد
// (idempotent) — وگرنه فهرست ابزارِ درستِ خودمان بی‌دلیل تغییر می‌کند.
func TestBuiltinToolSchemasPassValidation(t *testing.T) {
	sets := map[string]func() []toolDef{
		"agent":    agentToolDefs,
		"subagent": subagentToolDefs,
	}
	for label, build := range sets {
		t.Run(label, func(t *testing.T) {
			defs := build()
			got, issues := prepareToolsForRequest(defs)
			if len(issues) != 0 {
				t.Fatalf("clean schemas must not need repair, got %d issues: %v", len(issues), issues)
			}
			if len(got) != len(defs) {
				t.Fatalf("tools dropped: got %d, want %d", len(got), len(defs))
			}
			for i := range defs {
				if got[i].Function.Name != defs[i].Function.Name {
					t.Fatalf("tool order changed at %d: %q != %q", i, got[i].Function.Name, defs[i].Function.Name)
				}
				assertValidToolParameters(t, got[i].Function.Name, got[i].Function.Parameters)
			}
			again, issues2 := prepareToolsForRequest(got)
			if len(issues2) != 0 {
				t.Fatalf("second pass must be a no-op, got %v", issues2)
			}
			b1, _ := json.Marshal(got)
			b2, _ := json.Marshal(again)
			if string(b1) != string(b2) {
				t.Fatalf("sanitizer is not idempotent")
			}
		})
	}
}

// TestSanitizeToolParametersFixesStrictProviderRejects: هر نقص شناخته‌شدهٔ شمای
// ابزار باید به آبجکت معتبر تبدیل شود، نه اینکه به سرویس‌دهنده برسد.
func TestSanitizeToolParametersFixesStrictProviderRejects(t *testing.T) {
	propOf := func(t *testing.T, params map[string]interface{}, name string) map[string]interface{} {
		t.Helper()
		props, ok := params["properties"].(map[string]interface{})
		if !ok {
			t.Fatalf("properties is not an object: %#v", params["properties"])
		}
		p, ok := props[name].(map[string]interface{})
		if !ok {
			t.Fatalf("property %q is not an object: %#v", name, props[name])
		}
		return p
	}
	reqOf := func(t *testing.T, params map[string]interface{}) []string {
		t.Helper()
		req, ok := params["required"].([]string)
		if !ok || req == nil {
			t.Fatalf("required must be a non-nil []string, got %#v", params["required"])
		}
		return req
	}

	t.Run("nil parameters", func(t *testing.T) {
		params, issues := sanitizeToolParameters(nil)
		if len(issues) != 0 {
			t.Fatalf("nil schema is normal, got issues %v", issues)
		}
		if params["type"] != "object" || len(reqOf(t, params)) != 0 {
			t.Fatalf("nil schema must become an empty object: %#v", params)
		}
	})

	t.Run("null properties", func(t *testing.T) {
		params, _ := sanitizeToolParameters(map[string]interface{}{"type": "object", "properties": nil})
		if props, ok := params["properties"].(map[string]interface{}); !ok || props == nil {
			t.Fatalf("properties must be a non-nil object: %#v", params["properties"])
		}
	})

	t.Run("null property schema", func(t *testing.T) {
		params, issues := sanitizeToolParameters(map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"a": nil},
		})
		if p := propOf(t, params, "a"); p["type"] != "string" {
			t.Fatalf("null property must become a string, got %#v", p)
		}
		if len(issues) == 0 {
			t.Fatalf("repair must be reported")
		}
	})

	t.Run("array without items", func(t *testing.T) {
		params, _ := sanitizeToolParameters(map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"a": map[string]interface{}{"type": "array"}},
		})
		items, ok := propOf(t, params, "a")["items"].(map[string]interface{})
		if !ok || items["type"] != "string" {
			t.Fatalf("array items must be a string schema, got %#v", propOf(t, params, "a")["items"])
		}
	})

	t.Run("required with missing property", func(t *testing.T) {
		params, _ := sanitizeToolParameters(map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{"a": map[string]interface{}{"type": "string"}},
			"required":   []interface{}{"a", "ghost", "a"},
		})
		req := reqOf(t, params)
		if len(req) != 1 || req[0] != "a" {
			t.Fatalf("required must keep only existing, unique names, got %v", req)
		}
	})

	t.Run("required not an array", func(t *testing.T) {
		params, issues := sanitizeToolParameters(map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"a": map[string]interface{}{"type": "string"}}, "required": "a",
		})
		if len(reqOf(t, params)) != 0 || len(issues) == 0 {
			t.Fatalf("non-array required must be emptied and reported: %#v", params["required"])
		}
	})

	t.Run("unknown type", func(t *testing.T) {
		params, _ := sanitizeToolParameters(map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"a": map[string]interface{}{"type": "str"}},
		})
		if p := propOf(t, params, "a"); p["type"] != "string" {
			t.Fatalf("unknown type must become string, got %#v", p)
		}
	})

	t.Run("empty enum", func(t *testing.T) {
		params, _ := sanitizeToolParameters(map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"a": map[string]interface{}{"type": "string", "enum": []interface{}{}}},
		})
		if _, ok := propOf(t, params, "a")["enum"]; ok {
			t.Fatalf("empty enum must be removed")
		}
	})

	t.Run("unresolved refs and unknown keywords", func(t *testing.T) {
		params, _ := sanitizeToolParameters(map[string]interface{}{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"$id":     "tool",
			"strict":  true,
			"type":    "object",
			"properties": map[string]interface{}{
				"a": map[string]interface{}{"$ref": "#/$defs/x"},
			},
			"$defs": map[string]interface{}{"x": map[string]interface{}{"type": "string"}},
		})
		for _, k := range []string{"$schema", "$id", "strict", "$defs"} {
			if _, ok := params[k]; ok {
				t.Fatalf("top-level %q must be removed: %#v", k, params)
			}
		}
		p := propOf(t, params, "a")
		if _, ok := p["$ref"]; ok {
			t.Fatalf("$ref must be removed: %#v", p)
		}
		if p["type"] != "string" {
			t.Fatalf("typeless ref property must become a string, got %#v", p)
		}
	})

	t.Run("top-level type forced to object", func(t *testing.T) {
		params, issues := sanitizeToolParameters(map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}})
		if params["type"] != "object" {
			t.Fatalf("tool parameters must be an object, got %#v", params["type"])
		}
		if len(issues) == 0 {
			t.Fatalf("forcing object must be reported")
		}
	})

	t.Run("properties not an object", func(t *testing.T) {
		params, _ := sanitizeToolParameters(map[string]interface{}{"type": "object", "properties": []interface{}{"a"}})
		if props, ok := params["properties"].(map[string]interface{}); !ok || len(props) != 0 {
			t.Fatalf("properties must be an empty object, got %#v", params["properties"])
		}
	})

	t.Run("deep nesting", func(t *testing.T) {
		leaf := map[string]interface{}{"type": "string"}
		cur := leaf
		for i := 0; i < toolSchemaMaxDepth+4; i++ {
			cur = map[string]interface{}{"type": "object", "properties": map[string]interface{}{"n": cur}}
		}
		params, _ := sanitizeToolParameters(map[string]interface{}{"type": "object", "properties": map[string]interface{}{"deep": cur}})
		assertValidToolParameters(t, "deep", params)
	})
}

// TestSentSchemasNeverContainNull: قرارداد نهایی — هر چیزی که عبور می‌کند
// JSON معتبر است، properties/required هرگز null نیستند و typeها مجازند.
func TestSentSchemasNeverContainNull(t *testing.T) {
	defs := append([]toolDef{}, agentToolDefs()...)
	defs = append(defs, customToolDefs([]CustomTool{
		{Name: "echo", Command: "echo {{text}}", Description: "d",
			Parameters: `{"type":"object","properties":{"text":null,"list":{"type":"array"}},"required":["text","nope"]}`},
	})...)
	defs = append(defs, mcpExposeTool("fake", mcpToolDef{
		Name:        "query",
		Description: "q",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"$ref":"#/$defs/q"}}}`),
	}, "mcp_fake_query"))

	got, issues := prepareToolsForRequest(defs)
	if len(got) != len(defs) {
		t.Fatalf("valid names must all survive, got %d of %d (issues: %v)", len(got), len(defs), issues)
	}
	for _, def := range got {
		assertValidToolParameters(t, def.Function.Name, def.Function.Parameters)
	}
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("request tools must marshal: %v", err)
	}
	for _, bad := range []string{`"properties":null`, `"required":null`, `"$ref"`, `"$schema"`} {
		if strings.Contains(string(body), bad) {
			t.Fatalf("serialized tools must not contain %s: %s", bad, string(body))
		}
	}
}

// TestPrepareToolsDropsInvalidNamesAndDuplicates: نام خراب/تکراری فقط همان یک
// ابزار را حذف می‌کند (نه کل درخواست) و حذف گزارش می‌شود.
func TestPrepareToolsDropsInvalidNamesAndDuplicates(t *testing.T) {
	defs := []toolDef{
		newToolDef("read_file", "first"),
		newToolDef("read_file", "duplicate"),
		newToolDef("bad name", "space is not allowed"),
		newToolDef("", "empty"),
		newToolDef(strings.Repeat("a", toolNameMaxLen+1), "too long"),
		newToolDef("custom_ok", ""),
	}
	got, issues := prepareToolsForRequest(defs)
	if len(got) != 2 {
		t.Fatalf("want 2 surviving tools, got %d: %#v", len(got), got)
	}
	if got[0].Function.Description != "first" {
		t.Fatalf("duplicate must keep the first definition, got %q", got[0].Function.Description)
	}
	if got[1].Function.Description != "custom_ok" {
		t.Fatalf("empty description must fall back to the name, got %q", got[1].Function.Description)
	}
	dropped := 0
	for _, is := range issues {
		if is.Dropped {
			dropped++
		}
	}
	if dropped != 4 {
		t.Fatalf("want 4 dropped-tool issues, got %d (%v)", dropped, issues)
	}
}

// newToolDef کمک تست: تعریف با شمای خنثی.
func newToolDef(name, desc string) toolDef {
	return toolDef{Type: "function", Function: toolFunctionDef{
		Name: name, Description: desc, Parameters: emptyToolObjectSchema(),
	}}
}

// assertValidToolParameters شمای سریال‌شده را می‌گردد و قیدهای هر دو API را
// می‌سنجد (آبجکت ریشه، properties/required غیر-null، typeهای مجاز).
func assertValidToolParameters(t *testing.T, tool string, raw interface{}) {
	t.Helper()
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("%s: parameters must be JSON-serializable: %v", tool, err)
	}
	var root map[string]interface{}
	if err := json.Unmarshal(b, &root); err != nil {
		t.Fatalf("%s: parameters must be a JSON object: %v", tool, err)
	}
	if root["type"] != "object" {
		t.Fatalf("%s: parameters.type = %#v, want object", tool, root["type"])
	}
	if _, ok := root["properties"].(map[string]interface{}); !ok {
		t.Fatalf("%s: properties must be an object: %#v", tool, root["properties"])
	}
	if _, ok := root["required"].([]interface{}); !ok {
		t.Fatalf("%s: required must be an array: %#v", tool, root["required"])
	}
	if strings.Contains(string(b), "null") {
		// فقط nullهای ساختاری ممنوع‌اند؛ مقدار enum/default می‌تواند null باشد.
		if strings.Contains(string(b), `"properties":null`) || strings.Contains(string(b), `"required":null`) {
			t.Fatalf("%s: null properties/required: %s", tool, string(b))
		}
	}
	walkSchemaTypes(t, tool, b)
}

// walkSchemaTypes هر گرهٔ شمای سریال‌شده را برای typeهای مجاز می‌گردد.
func walkSchemaTypes(t *testing.T, tool string, raw []byte) {
	t.Helper()
	var v interface{}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%s: invalid JSON schema: %v", tool, err)
	}
	var walk func(node interface{})
	walk = func(node interface{}) {
		switch n := node.(type) {
		case map[string]interface{}:
			if tv, ok := n["type"]; ok {
				switch tt := tv.(type) {
				case string:
					if !toolSchemaTypes[tt] {
						t.Fatalf("%s: invalid schema type %q", tool, tt)
					}
				case []interface{}:
					for _, it := range tt {
						if s, _ := it.(string); !toolSchemaTypes[s] {
							t.Fatalf("%s: invalid union schema type %q", tool, s)
						}
					}
				}
			}
			for k, child := range n {
				if k == "default" || k == "examples" || k == "const" || k == "enum" {
					continue // دادهٔ نمونه، نه شمای زیرین
				}
				walk(child)
			}
		case []interface{}:
			for _, child := range n {
				walk(child)
			}
		}
	}
	walk(v)
}
