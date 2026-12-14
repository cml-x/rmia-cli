package project

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// The operations of a commit of the project service.
const (
	Create = "create"
	Update = "update"
	Delete = "delete"
)

// Change is one file of a commit. SHA is the blob of the file on the platform, for an update or a
// deletion.
type Change struct {
	Operation string
	Path      string
	SHA       string
}

// BlobSHA is the identifier Git gives a file's content, which Gitea, GitHub and GitLab return as
// its sha.
func BlobSHA(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// IgnoreFile is the file, at the top of a project folder, whose lines name the paths not to push.
const IgnoreFile = ".rmiaignore"

type ignorePattern struct {
	glob    string
	dirOnly bool
}

// Ignore holds the patterns of a .rmiaignore. The folder .git is always left out.
type Ignore struct {
	patterns []ignorePattern
}

// ReadIgnore reads the .rmiaignore of root; without one, only .git is left out.
func ReadIgnore(root string) (Ignore, error) {
	var ig Ignore
	f, err := os.Open(filepath.Join(root, IgnoreFile))
	if errors.Is(err, os.ErrNotExist) {
		return ig, nil
	}
	if err != nil {
		return ig, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p := ignorePattern{glob: strings.TrimPrefix(line, "/")}
		if strings.HasSuffix(p.glob, "/") {
			p.dirOnly = true
			p.glob = strings.TrimRight(p.glob, "/")
		}
		if p.glob == "" {
			continue
		}
		if _, err := path.Match(p.glob, ""); err != nil {
			return ig, fmt.Errorf("%s: %q is not a valid pattern", IgnoreFile, line)
		}
		ig.patterns = append(ig.patterns, p)
	}
	return ig, scanner.Err()
}

// Excludes tells whether the path, relative to the folder with forward slashes, is left out,
// itself or through one of its folders.
func (ig Ignore) Excludes(rel string, dir bool) bool {
	parts := strings.Split(rel, "/")
	for i := range parts {
		isDir := dir || i < len(parts)-1
		if ig.matches(strings.Join(parts[:i+1], "/"), parts[i], isDir) {
			return true
		}
	}
	return false
}

func (ig Ignore) matches(rel, base string, dir bool) bool {
	if dir && base == ".git" {
		return true
	}
	for _, p := range ig.patterns {
		if p.dirOnly && !dir {
			continue
		}
		if ok, _ := path.Match(p.glob, rel); ok {
			return true
		}
		if ok, _ := path.Match(p.glob, base); ok {
			return true
		}
	}
	return false
}

// LocalFiles gives the files of root to push, path → blob SHA, the paths relative to root with
// forward slashes.
func LocalFiles(root string, ig Ignore) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if ig.Excludes(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = BlobSHA(data)
		return nil
	})
	return files, err
}

// Compare gives the changes that make remote the same as local, sorted by path. A remote file
// absent locally is deleted with withDeletes, and returned in left otherwise.
func Compare(local, remote map[string]string, withDeletes bool) (changes []Change, left []string) {
	for p, sha := range local {
		remoteSHA, found := remote[p]
		switch {
		case !found:
			changes = append(changes, Change{Operation: Create, Path: p})
		case remoteSHA != sha:
			changes = append(changes, Change{Operation: Update, Path: p, SHA: remoteSHA})
		}
	}
	for p, sha := range remote {
		if _, found := local[p]; found {
			continue
		}
		if withDeletes {
			changes = append(changes, Change{Operation: Delete, Path: p, SHA: sha})
		} else {
			left = append(left, p)
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	sort.Strings(left)
	return changes, left
}
