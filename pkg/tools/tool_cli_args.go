package tools

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
)

func rawToolCLIArgs(words []string) (string, bool) {
	if len(words) == 0 {
		return "{}", true
	}
	if len(words) != 1 {
		return "", false
	}
	text := strings.TrimSpace(words[0])
	return text, text == "" || text == "-" || text == "null" || strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")
}

func parseToolCLIJSON(text string, stdin io.Reader) (map[string]any, error) {
	if text == "-" {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return nil, err
		}
		text = string(data)
	}
	if strings.TrimSpace(text) == "" {
		text = "{}"
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(text), &args); err != nil {
		return nil, fmt.Errorf("args must be a JSON object: %w", err)
	}
	if args == nil {
		return nil, fmt.Errorf("args must be a JSON object")
	}
	return args, nil
}

func parseJobsCLIArgs(words []string) (map[string]any, error) {
	if len(words) == 0 || len(words) == 1 && words[0] == "list" {
		return map[string]any{"action": "list"}, nil
	}
	if len(words) == 1 && strings.HasPrefix(words[0], "shell-job-") {
		return map[string]any{"action": "status", "job_id": words[0]}, nil
	}
	if len(words) == 2 && strings.TrimSpace(words[1]) != "" && !strings.HasPrefix(words[1], "-") {
		switch words[0] {
		case "status", "tail", "stop":
			return map[string]any{"action": words[0], "job_id": words[1]}, nil
		}
	}
	return nil, fmt.Errorf("invalid job command. See alice jobs --help")
}

func parseToolCLIOptions(words []string, schema map[string]any, stdin io.Reader) (map[string]any, error) {
	properties, _ := schema["properties"].(map[string]any)
	args := make(map[string]any)
	var positional []string
	readInput := sync.OnceValues(func() ([]byte, error) { return io.ReadAll(stdin) })
	for i := 0; i < len(words); i++ {
		word := words[i]
		if word == "--" {
			positional = append(positional, words[i+1:]...)
			break
		}
		if !strings.HasPrefix(word, "--") {
			positional = append(positional, word)
			continue
		}
		flag, value, inline := strings.Cut(word[2:], "=")
		name := toolCLIPropertyName(properties, flag)
		property, ok := properties[name].(map[string]any)
		if !ok && !inline && strings.HasPrefix(flag, "no-") {
			name = toolCLIPropertyName(properties, flag[3:])
			if candidate, _ := properties[name].(map[string]any); candidate["type"] == "boolean" {
				args[name] = false
				continue
			}
		}
		if !ok {
			return nil, fmt.Errorf("unknown argument --%s", flag)
		}
		if !inline {
			if property["type"] == "boolean" {
				args[name] = true
				continue
			}
			if i+1 == len(words) || strings.HasPrefix(words[i+1], "--") {
				return nil, fmt.Errorf("--%s needs a value", flag)
			}
			i++
			value = words[i]
		}
		if value == "-" && property["type"] == "string" {
			data, err := readInput()
			if err != nil {
				return nil, fmt.Errorf("read --%s from stdin: %w", flag, err)
			}
			value = strings.TrimRight(string(data), "\n")
		}
		if err := putToolCLIValue(args, name, value, property); err != nil {
			return nil, err
		}
	}

	required, _ := schema["required"].([]any)
	var slots []string
	for _, entry := range required {
		name, _ := entry.(string)
		if _, present := args[name]; !present && properties[name] != nil {
			slots = append(slots, name)
		}
	}
	if len(positional) > len(slots) {
		return nil, fmt.Errorf("too many positional arguments; use --name value for optional parameters")
	}
	for i, word := range positional {
		name := slots[i]
		property, _ := properties[name].(map[string]any)
		if err := putToolCLIValue(args, name, word, property); err != nil {
			return nil, err
		}
	}
	return args, validateToolArgs(schema, args)
}

func toolCLIPropertyName(properties map[string]any, flag string) string {
	if _, ok := properties[flag]; ok {
		return flag
	}
	return strings.ReplaceAll(flag, "-", "_")
}

func putToolCLIValue(args map[string]any, name, text string, property map[string]any) error {
	if property["type"] == "array" && !strings.HasPrefix(strings.TrimSpace(text), "[") {
		item, _ := property["items"].(map[string]any)
		value, err := toolCLIValue(name, text, item)
		if err != nil {
			return err
		}
		items, _ := args[name].([]any)
		args[name] = append(items, value)
		return nil
	}
	value, err := toolCLIValue(name, text, property)
	if err != nil {
		return err
	}
	args[name] = value
	return nil
}

func toolCLIValue(name, text string, property map[string]any) (any, error) {
	kind, _ := property["type"].(string)
	var value any
	var err error
	switch kind {
	case "integer":
		value, err = strconv.ParseInt(text, 10, 64)
	case "boolean":
		value, err = strconv.ParseBool(text)
	case "number", "object", "array":
		err = json.Unmarshal([]byte(text), &value)
	default:
		return text, nil
	}
	if err != nil {
		return nil, fmt.Errorf("--%s expects %s: %w", name, kind, err)
	}
	return value, nil
}

func printToolCLIHelp(out io.Writer, name string, tool toolCLIDescription) {
	fmt.Fprintf(out, "alice %s\n%s\n", name, tool.Description)
	properties, _ := tool.Parameters["properties"].(map[string]any)
	required := extractRequiredSet(tool.Parameters["required"])
	for _, name := range slices.Sorted(maps.Keys(properties)) {
		property, _ := properties[name].(map[string]any)
		kind, _ := property["type"].(string)
		description, _ := property["description"].(string)
		if _, ok := required[name]; ok {
			kind += ", required"
		}
		fmt.Fprintf(out, "  --%s (%s) %s\n", strings.ReplaceAll(name, "_", "-"), kind, description)
	}
}
