package project

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func archiveOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(content))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractDropsTheFolderOfTheProvider(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "orders")
	n, err := Extract(archiveOf(t, map[string]string{
		"orders-main-1a2b/":                "",
		"orders-main-1a2b/README.md":       "# orders",
		"orders-main-1a2b/src/routes.yaml": "- from: timer",
	}), dir)
	if err != nil || n != 2 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "src", "routes.yaml"))
	if err != nil || string(data) != "- from: timer" {
		t.Fatalf("%q, %v", data, err)
	}
}

func TestExtractKeepsAnArchiveWithoutTopFolderAsItIs(t *testing.T) {
	dir := t.TempDir()
	if _, err := Extract(archiveOf(t, map[string]string{"a.txt": "a", "b/c.txt": "c"}), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b", "c.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestExtractNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("x"), 0o644)
	_, err := Extract(archiveOf(t, map[string]string{"top/a.txt": "a"}), dir)
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("err = %v", err)
	}
}

func TestExtractRefusesAPathOutOfItsFolder(t *testing.T) {
	_, err := Extract(archiveOf(t, map[string]string{"../evil.txt": "x"}), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "out of its folder") {
		t.Fatalf("err = %v", err)
	}
}
