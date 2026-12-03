package fstools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsProtectedSecretPath(t *testing.T) {
	blocked := []string{
		"/opt/picoclaw/launcher/.security.yml",
		"/opt/picoclaw/launcher/.security-before-qq.LhnDdi",
		"/opt/picoclaw/launcher/auth.json",
		"/opt/picoclaw/launcher/launcher-auth.db",
		"/opt/open-xiaoai-bridge/app/config.py",
		"/opt/open-xiaoai-bridge/app/mijia/auth.json",
		"/data/alice-backup/secrets.key",
		"/data/alice-backup/id_ed25519",
		"/opt/picoclaw/backup-repo/secrets.tar.gz.enc",
	}
	for _, p := range blocked {
		if !IsProtectedSecretPath(p) {
			t.Errorf("IsProtectedSecretPath(%q) = false, want true", p)
		}
	}

	allowed := []string{
		"/opt/picoclaw/launcher/config.json",
		"/opt/picoclaw/state/workspace/SOUL.md",
		"/opt/picoclaw/state/workspace/memory/MEMORY.md",
		"/opt/open-xiaoai-bridge/app/runtime_settings.json",
		"/tmp/oxbridge.log",
	}
	for _, p := range allowed {
		if IsProtectedSecretPath(p) {
			t.Errorf("IsProtectedSecretPath(%q) = true, want false", p)
		}
	}
}

func TestSecretGuardedFs_BlocksReadAndWrite(t *testing.T) {
	dir := t.TempDir()
	secPath := filepath.Join(dir, ".security.yml")
	okPath := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(secPath, []byte("api_key: secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okPath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	gfs := buildFs(dir, false, nil)
	if _, err := gfs.ReadFile(secPath); err == nil {
		t.Fatalf("expected ReadFile(.security.yml) to be denied")
	}
	if err := gfs.WriteFile(secPath, []byte("overwrite")); err == nil {
		t.Fatalf("expected WriteFile(.security.yml) to be denied")
	}
	data, err := gfs.ReadFile(okPath)
	if err != nil || string(data) != "hello" {
		t.Fatalf("expected normal file read to succeed, got data=%q err=%v", string(data), err)
	}
}
