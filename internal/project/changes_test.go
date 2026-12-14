package project

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestBlobSHAIsTheOneOfGit(t *testing.T) {
	if got := BlobSHA(nil); got != "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391" {
		t.Errorf("empty: %s", got)
	}
	if got := BlobSHA([]byte("hello\n")); got != "ce013625030ba8dba906f756967f9e9ca394464a" {
		t.Errorf("hello: %s", got)
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLocalFilesLeaveOutGitAndWhatRmiaignoreNames(t *testing.T) {
	root := writeTree(t, map[string]string{
		".git/config":        "x",
		".rmiaignore":        "# local only\n*.log\ntarget/\n/secrets.env\nsrc/tmp*\n",
		"routes.yaml":        "- from: kafka",
		"app.log":            "x",
		"src/a/debug.log":    "x",
		"src/tmp1.yaml":      "x",
		"src/b.yaml":         "b",
		"target/out.jar":     "x",
		"secrets.env":        "x",
		"docs/target":        "a file named as an ignored folder",
		"docs/target2/x.txt": "x",
	})
	ig, err := ReadIgnore(root)
	if err != nil {
		t.Fatal(err)
	}
	files, err := LocalFiles(root, ig)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	want := map[string]bool{".rmiaignore": true, "routes.yaml": true, "src/b.yaml": true, "docs/target": true, "docs/target2/x.txt": true}
	if len(files) != len(want) {
		t.Fatalf("files = %v", paths)
	}
	for p := range want {
		if _, ok := files[p]; !ok {
			t.Errorf("%s missing from %v", p, paths)
		}
	}
	if files["src/b.yaml"] != BlobSHA([]byte("b")) {
		t.Errorf("sha = %s", files["src/b.yaml"])
	}
}

func TestExcludesThroughAFolder(t *testing.T) {
	ig := Ignore{patterns: []ignorePattern{{glob: "build", dirOnly: true}}}
	if !ig.Excludes("build/x/y.txt", false) || ig.Excludes("build", false) || !ig.Excludes("build", true) {
		t.Fatal("dir-only pattern not applied as a folder")
	}
	if !ig.Excludes(".git/HEAD", false) {
		t.Fatal(".git kept")
	}
}

func TestReadIgnoreRefusesABadPattern(t *testing.T) {
	root := writeTree(t, map[string]string{".rmiaignore": "[\n"})
	if _, err := ReadIgnore(root); err == nil {
		t.Fatal("no error")
	}
}

func TestCompareCreatesUpdatesAndDeletesOnlyWhenAsked(t *testing.T) {
	local := map[string]string{"a": "1", "b": "2", "c": "3"}
	remote := map[string]string{"a": "1", "b": "old", "d": "4"}
	changes, left := Compare(local, remote, false)
	want := []Change{{Operation: Update, Path: "b", SHA: "old"}, {Operation: Create, Path: "c"}}
	if !reflect.DeepEqual(changes, want) || !reflect.DeepEqual(left, []string{"d"}) {
		t.Fatalf("changes = %+v, left = %v", changes, left)
	}
	changes, left = Compare(local, remote, true)
	want = append(want, Change{Operation: Delete, Path: "d", SHA: "4"})
	if !reflect.DeepEqual(changes, want) || left != nil {
		t.Fatalf("changes = %+v, left = %v", changes, left)
	}
}
