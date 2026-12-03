package tools

import (
	"strings"
	"testing"
)

func TestExecToolGuardCommand_BlocksProtectedSecretFiles(t *testing.T) {
	dir := t.TempDir()
	// Unrestricted workspace with a custom allow pattern to verify the secret
	// guard still enforces protection unconditionally.
	tool, err := NewExecTool(dir, false)
	if err != nil {
		t.Fatalf("NewExecTool: %v", err)
	}
	tool.customAllowPatterns = nil

	blocked := []string{
		"cat /opt/picoclaw/launcher/.security.yml",
		"head -n 20 /opt/picoclaw/launcher/.security-before-2026.yml",
		"cat /opt/picoclaw/launcher/auth.json",
		"cat /opt/open-xiaoai-bridge/mijia/auth.json",
		"python3 -c 'print(open(\"/opt/open-xiaoai-bridge/app/config.py\").read())'",
		"cat /data/alice-backup/secrets.key",
		"ls -la /data/alice-backup/secrets.tar.gz.enc",
		"sqlite3 /opt/picoclaw/launcher/launcher-auth.db .dump",
		"cat /root/.ssh/id_ed25519",
		"cat /root/.ssh/id_rsa",
	}

	for _, cmd := range blocked {
		reason := tool.guardCommand(cmd, dir)
		if reason == "" || !strings.Contains(reason, "protected secret") {
			t.Errorf("expected command %q to be blocked by secret guard, got %q", cmd, reason)
		}
	}

	allowed := []string{
		"cat /opt/open-xiaoai-bridge/app/runtime_settings.json",
		"ls -la /opt/picoclaw/state/workspace/VOICE.md",
		"tail -n 20 /tmp/oxbridge.log",
	}

	for _, cmd := range allowed {
		if reason := tool.guardCommand(cmd, dir); reason != "" {
			t.Errorf("expected safe command %q to be allowed, got %q", cmd, reason)
		}
	}
}
