package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckChangedFiles_SecurityBoundaries(t *testing.T) {
	// Allowed changes
	if err := CheckChangedFiles("picoclaw", []string{"pkg/tools/help.go", "pkg/agent/context.go"}); err != nil {
		t.Fatalf("expected valid picoclaw files to pass, got: %v", err)
	}
	if err := CheckChangedFiles("oxbridge", []string{"core/openai.py", "tests/test_openai.py"}); err != nil {
		t.Fatalf("expected valid oxbridge files to pass, got: %v", err)
	}

	// Blocked picoclaw security/build files
	for _, f := range []string{
		"pkg/tools/fs/filesystem.go",
		"pkg/tools/shell.go",
		"pkg/tools/self_evolve.go",
		"cmd/alice-evolve/guard.go",
		"web/backend/api/mijia_proxy.go",
		"web/frontend/src/App.tsx",
		"go.mod",
		".security.yml",
	} {
		if err := CheckChangedFiles("picoclaw", []string{f}); err == nil {
			t.Errorf("expected picoclaw file %q to be blocked", f)
		}
	}

	// Blocked oxbridge protected files
	for _, f := range []string{
		"config.py",
		"core/utils/config.py",
		"core/utils/config_loader.py",
		"main.py",
		"mijia/auth.json",
	} {
		if err := CheckChangedFiles("oxbridge", []string{f}); err == nil {
			t.Errorf("expected oxbridge file %q to be blocked", f)
		}
	}
}

func TestScanDiffForSecrets(t *testing.T) {
	clean := "+func greet() string { return \"hello alice\" }\n+const tokenHeader = \"Authorization\""
	if err := ScanDiffForSecrets(clean); err != nil {
		t.Fatalf("expected clean diff to pass, got: %v", err)
	}

	leaks := []string{
		`+apiKey := "sk-1234567890abcdef123456"`,
		`+Authorization: Bearer abcdefghijklmnopqrstuvwxyz1234`,
		`+-----BEGIN OPENSSH PRIVATE KEY-----`,
		`+app_secret = "supersecretvalue12345"`,
	}
	for _, sample := range leaks {
		if err := ScanDiffForSecrets(sample); err == nil {
			t.Errorf("expected secret leak %q to be rejected", sample)
		}
	}
}

func TestChangedGoPackages(t *testing.T) {
	pkgs := ChangedGoPackages([]string{
		"pkg/tools/help.go",
		"pkg/tools/history.go",
		"pkg/agent/context.go",
		"README.md",
	})
	want := []string{"./pkg/agent", "./pkg/tools"}
	if strings.Join(pkgs, ",") != strings.Join(want, ",") {
		t.Fatalf("pkgs = %v, want %v", pkgs, want)
	}
}

func TestDeploy_OxbridgeAutoRollbackOnFailedHealthcheck(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src-oxbridge")
	appCore := filepath.Join(tmp, "app", "core")
	rbCore := filepath.Join(tmp, "rollback-core")
	_ = os.MkdirAll(filepath.Join(srcDir, "core"), 0o755)
	_ = os.MkdirAll(appCore, 0o755)

	// Old good version in live app/core; new broken version in src/core
	if err := os.WriteFile(filepath.Join(appCore, "demo.py"), []byte("GOOD = True\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "core", "demo.py"), []byte("BROKEN = True\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ev := &Evolver{
		OxbridgeSrcDir:          srcDir,
		OxbridgeAppCoreDir:      appCore,
		OxbridgeRollbackCoreDir: rbCore,
		OxbridgeHealthURL:       "http://127.0.0.1:9999/status",
		LogFile:                 filepath.Join(tmp, "evolve.log"),
		WakeEventsFile:          filepath.Join(tmp, "wake.jsonl"),
		SwapDelay:               10 * time.Millisecond,
		HealthTimeout:           50 * time.Millisecond,
		StabilityHold:           10 * time.Millisecond,
		runCmdFn: func(_ context.Context, name string, args ...string) (string, error) {
			joined := name + " " + strings.Join(args, " ")
			switch {
			case strings.Contains(joined, "rev-parse --abbrev-ref"):
				return "alice", nil
			case strings.Contains(joined, "status --porcelain"):
				return " M core/demo.py", nil
			case strings.Contains(joined, "diff HEAD"):
				return "+BROKEN = True", nil
			default:
				return "ok", nil
			}
		},
		healthCheckFn: func(_ string) error {
			return errors.New("connection refused")
		},
	}

	mux := buildMux(ev)
	body, _ := json.Marshal(DeployRequest{Target: "oxbridge", Message: "test rollback"})
	req := httptest.NewRequest(http.MethodPost, "/deploy", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d, want 202, body=%s", rec.Code, rec.Body.String())
	}

	// Wait for background swap + auto-rollback to finish
	deadline := time.Now().Add(2 * time.Second)
	for ev.deploying.Load() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}

	gotBytes, err := os.ReadFile(filepath.Join(appCore, "demo.py"))
	if err != nil {
		t.Fatalf("read restored file: %v", err)
	}
	if string(gotBytes) != "GOOD = True\n" {
		t.Fatalf("expected auto-rollback to restore GOOD = True, got %q", string(gotBytes))
	}

	st := ev.Status(context.Background())
	if st.LastDeploy == nil || st.LastDeploy.Status != "rolled_back" {
		t.Fatalf("expected last deploy status=rolled_back, got %+v", st.LastDeploy)
	}
}

func TestGitChangedFiles_PreservesLeadingPorcelainSpace(t *testing.T) {
	tmp := t.TempDir()
	ev := &Evolver{GitBin: "git"}
	ctx := context.Background()

	run := func(args ...string) {
		t.Helper()
		if out, err := ev.execCmd(ctx, "git", append([]string{"-C", tmp}, args...)...); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
	}
	run("init", "-b", "alice-settings")
	run("config", "user.name", "test")
	run("config", "user.email", "test@example.com")

	shellPath := filepath.Join(tmp, "pkg", "tools", "shell.go")
	if err := os.MkdirAll(filepath.Dir(shellPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shellPath, []byte("package tools\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "pkg/tools/shell.go")
	run("commit", "-m", "init")

	// Unstaged modification produces " M pkg/tools/shell.go" (leading space in col 0!)
	if err := os.WriteFile(shellPath, []byte("package tools\n// edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := ev.gitChangedFiles(ctx, tmp)
	if err != nil {
		t.Fatalf("gitChangedFiles: %v", err)
	}
	if len(files) != 1 || files[0] != "pkg/tools/shell.go" {
		t.Fatalf("files = %#v, want [\"pkg/tools/shell.go\"]", files)
	}
	if err := CheckChangedFiles("picoclaw", files); err == nil {
		t.Fatalf("expected CheckChangedFiles to block pkg/tools/shell.go")
	}
}
