package tools

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// RenderCodeModeDeclarations describes the tools available through run_code and the shell CLI.
func (r *ToolRegistry) RenderCodeModeDeclarations() string {
	return r.RenderTypeScriptDeclarations(codeModeHiddenTools...)
}

var codeModeHiddenTools = []string{"exec", ShellToolName, RunCodeToolName}

func isCodeModeHidden(name string) bool {
	return slices.Contains(codeModeHiddenTools, name)
}

func clampTimeout(v any, fallback, limit time.Duration) time.Duration {
	var ms float64
	switch n := v.(type) {
	case int:
		ms = float64(n)
	case int64:
		ms = float64(n)
	case float64:
		ms = n
	case json.Number:
		ms, _ = n.Float64()
	}
	if ms < 1 || ms != math.Trunc(ms) {
		return fallback
	}
	if ms >= float64(limit.Milliseconds()) {
		return limit
	}
	return time.Duration(ms) * time.Millisecond
}

// RenderTypeScriptDeclarations generates deterministic, compact TypeScript
// declarations for all callable tools in the registry (excluding any tool names
// listed in exclude, such as top-level wire tools "shell" and "run_code").
//
// This mirrors HCHogan/max's single-source tool contract: tools are defined
// once in ToolRegistry and automatically rendered into compact TypeScript
// signatures placed in the static cached system prompt.
func (r *ToolRegistry) RenderTypeScriptDeclarations(exclude ...string) string {
	excluded := make(map[string]struct{}, len(exclude))
	for _, name := range exclude {
		excluded[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
	}

	callable := r.ListCallableTools()
	var decls []string
	for _, t := range callable {
		name := strings.TrimSpace(t.Name())
		if name == "" {
			continue
		}
		if _, skip := excluded[strings.ToLower(name)]; skip {
			continue
		}
		decls = append(decls, renderToolTSDeclaration(t))
	}
	if len(decls) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("declare namespace tools {\n")
	for _, d := range decls {
		sb.WriteString(d)
		sb.WriteString("\n")
	}
	sb.WriteString("}")
	return sb.String()
}

func renderToolTSDeclaration(t Tool) string {
	params := t.Parameters()
	props, _ := params["properties"].(map[string]any)
	requiredSet := extractRequiredSet(params["required"])

	propNames := make([]string, 0, len(props))
	for k := range props {
		propNames = append(propNames, k)
	}
	sort.Strings(propNames)

	var fields []string
	var hints []string
	for _, k := range propNames {
		spec, _ := props[k].(map[string]any)
		tsType := jsonSchemaToTSType(spec)
		opt := "?"
		if _, req := requiredSet[k]; req {
			opt = ""
		}
		fields = append(fields, fmt.Sprintf("%s%s: %s", k, opt, tsType))
		if desc, _ := spec["description"].(string); strings.TrimSpace(desc) != "" {
			hints = append(hints, fmt.Sprintf("%s: %s", k, compactOneLine(desc, 96)))
		}
	}

	var sb strings.Builder
	desc := compactOneLine(t.Description(), 260)
	if desc != "" || len(hints) > 0 {
		sb.WriteString("  /** ")
		if desc != "" {
			sb.WriteString(desc)
		}
		if len(hints) > 0 {
			if desc != "" {
				sb.WriteString("\n   *  ")
			}
			sb.WriteString(strings.Join(hints, "; "))
		}
		sb.WriteString(" */\n")
	}

	if len(fields) == 0 {
		fmt.Fprintf(&sb, "  function %s(args?: {}): any;", t.Name())
	} else {
		argOpt := ""
		if len(requiredSet) == 0 {
			argOpt = "?"
		}
		fmt.Fprintf(&sb, "  function %s(args%s: { %s }): any;", t.Name(), argOpt, strings.Join(fields, "; "))
	}
	return sb.String()
}

func extractRequiredSet(raw any) map[string]struct{} {
	out := make(map[string]struct{})
	switch v := raw.(type) {
	case []string:
		for _, s := range v {
			out[s] = struct{}{}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				out[s] = struct{}{}
			}
		}
	}
	return out
}

func jsonSchemaToTSType(schema map[string]any) string {
	if schema == nil {
		return "any"
	}
	if enumType := enumToTSType(schema["enum"]); enumType != "" {
		return enumType
	}
	typ, _ := schema["type"].(string)
	switch typ {
	case "string":
		return "string"
	case "integer", "number":
		return "number"
	case "boolean":
		return "boolean"
	case "array":
		itemSchema, _ := schema["items"].(map[string]any)
		elem := jsonSchemaToTSType(itemSchema)
		if strings.Contains(elem, " | ") {
			return "(" + elem + ")[]"
		}
		return elem + "[]"
	case "object":
		props, ok := schema["properties"].(map[string]any)
		if !ok || len(props) == 0 {
			return "Record<string, any>"
		}
		reqSet := extractRequiredSet(schema["required"])
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			sub, _ := props[k].(map[string]any)
			opt := "?"
			if _, req := reqSet[k]; req {
				opt = ""
			}
			parts = append(parts, fmt.Sprintf("%s%s: %s", k, opt, jsonSchemaToTSType(sub)))
		}
		return "{ " + strings.Join(parts, "; ") + " }"
	default:
		return "any"
	}
}

func enumToTSType(raw any) string {
	var vals []string
	switch v := raw.(type) {
	case []string:
		for _, s := range v {
			vals = append(vals, fmt.Sprintf("%q", s))
		}
	case []any:
		for _, item := range v {
			switch iv := item.(type) {
			case string:
				vals = append(vals, fmt.Sprintf("%q", iv))
			case float64, int, bool:
				vals = append(vals, fmt.Sprintf("%v", iv))
			}
		}
	}
	if len(vals) == 0 {
		return ""
	}
	return strings.Join(vals, " | ")
}

func compactOneLine(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	s = strings.ReplaceAll(s, "*/", "* /")
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes-1]) + "…"
}
