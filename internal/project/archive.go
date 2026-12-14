// Package project puts the files of a repository of the platform on disk.
package project

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Extract writes the files of a zip archive of a repository into dir, without the folder the Git
// provider puts at the top of the archive. It returns how many files it wrote. dir must be
// absent or empty: nothing on disk is overwritten.
func Extract(archive []byte, dir string) (int, error) {
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return 0, fmt.Errorf("the archive cannot be read: %w", err)
	}
	if err := emptyDir(dir); err != nil {
		return 0, err
	}
	top := topFolder(reader.File)
	root, err := filepath.Abs(dir)
	if err != nil {
		return 0, err
	}
	written := 0
	for _, file := range reader.File {
		name := strings.TrimPrefix(file.Name, top)
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		target := filepath.Join(root, filepath.FromSlash(name))
		if !strings.HasPrefix(target, root+string(filepath.Separator)) {
			return written, fmt.Errorf("the archive holds a path out of its folder: %s", file.Name)
		}
		if err := writeFile(file, target); err != nil {
			return written, err
		}
		written++
	}
	return written, nil
}

// topFolder is the folder every entry of the archive is in, with its slash, or "" when there is none.
func topFolder(files []*zip.File) string {
	top := ""
	for _, file := range files {
		first, _, found := strings.Cut(file.Name, "/")
		if !found || first == ".." || first == "." {
			return ""
		}
		if top == "" {
			top = first
		} else if first != top {
			return ""
		}
	}
	if top == "" {
		return ""
	}
	return top + "/"
}

func emptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s already exists and is not empty: give another folder with --dir", dir)
	}
	return nil
}

func writeFile(file *zip.File, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	in, err := file.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	mode := os.FileMode(0o644)
	if file.Mode()&0o111 != 0 {
		mode = 0o755
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
