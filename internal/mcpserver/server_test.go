package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteTreeKeepsThePathOutOfTheDisk(t *testing.T) {
	files := []any{map[string]any{"path": "../../src/a.yaml", "content": "x"}}
	folder, pairs, err := writeTree(property{name: "file"}, files)
	defer os.RemoveAll(folder)
	if err != nil || len(pairs) != 1 {
		t.Fatalf("pairs = %v, err = %v", pairs, err)
	}
	name, path, _ := strings.Cut(pairs[0], "=")
	if name != "../../src/a.yaml" || filepath.Dir(path) != folder {
		t.Fatalf("pair = %s", pairs[0])
	}
	// A second = would let the caller name a file of the server.
	if _, _, err := writeTree(property{name: "file"}, []any{map[string]any{"path": "a=/etc/passwd", "content": "x"}}); err == nil {
		t.Fatal("a path with = is accepted")
	}
}
