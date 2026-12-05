package media

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatFileSurvivesNewStoreAndRejectsOversize(t *testing.T) {
	dir := t.TempDir()
	store := NewFileMediaStore().WithChatFiles(dir)
	if _, _, err := store.SaveChatFile(strings.NewReader("oversized"), "bad.txt", 4); !errors.Is(err, ErrChatFileTooLarge) {
		t.Fatalf("expected size limit error, got %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed upload left entries: %v, err %v", entries, err)
	}

	ref, _, err := store.SaveChatFile(strings.NewReader("test"), "../example.txt", 4)
	if err != nil {
		t.Fatal(err)
	}
	reopened := NewFileMediaStore().WithChatFiles(dir)
	path, meta, err := reopened.ResolveWithMeta(ref)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if string(data) != "test" || filepath.Ext(path) != ".txt" || meta.Filename != "example.txt" || err != nil {
		t.Fatalf("unexpected restored file: path %s, meta %+v, content %q, err %v", path, meta, data, err)
	}
	if _, _, err := reopened.ResolveWithMeta("media://chat-../../other"); err == nil {
		t.Fatal("malformed reference resolved")
	}
}
