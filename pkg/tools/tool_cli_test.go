package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestAliceCLIUsesTypedFlagsAndStdin(t *testing.T) {
	schema := map[string]any{
		"required": []any{"query"},
		"properties": map[string]any{
			"query":          map[string]any{"type": "string"},
			"max_items":      map[string]any{"type": "integer"},
			"include_logs":   map[string]any{"type": "boolean"},
			"tags":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"match_settings": map[string]any{"type": "object"},
		},
	}
	args, err := parseToolCLIOptions([]string{
		"--query", "-", "--max-items", "7", "--no-include-logs", "--tags", "a", "--tags=b", "--match-settings", `{"pattern":"x"}`,
	}, schema, strings.NewReader("test query\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"query": "test query", "max_items": int64(7), "include_logs": false,
		"tags": []any{"a", "b"}, "match_settings": map[string]any{"pattern": "x"},
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("parsed %#v, want %#v", args, want)
	}
	if _, err := parseToolCLIOptions([]string{"--query", "test", "--max-items", "7.5"}, schema, strings.NewReader("")); err == nil {
		t.Fatal("an integer flag accepted a fractional value")
	}
}

func TestAliceLauncherWorksInChildShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell commands")
	}
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	bridge := NewToolBridge(NewToolRegistry())
	dir := bridge.cliBinDir()
	if dir == "" {
		t.Fatal("launcher directory is missing")
	}
	fake := filepath.Join(home, "fake gateway")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '<%s>\\n' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", `sh -c 'alice help "cron and timers"'`)
	cmd.Env = append(shellBaseEnv(dir), aliceBinaryEnv+"="+fake)
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != "<tool>\n<help>\n<cron and timers>\n" {
		t.Fatalf("alice forwarded %q, err=%v", out, err)
	}
}
