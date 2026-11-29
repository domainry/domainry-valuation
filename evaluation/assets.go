package evaluation

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type treeEntry struct {
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Executable bool   `json:"executable"`
}

func FileSHA256(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("evaluation asset is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err = io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func TreeSHA256(root string) (string, error) {
	entries, err := treeEntries(root)
	if err != nil {
		return "", err
	}
	return hashJSON(entries)
}

func treeEntries(root string) ([]treeEntry, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	entries := []treeEntry{}
	err = filepath.WalkDir(root, func(path string, item fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !item.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("evaluation trees cannot contain links or special files: %s", path)
		}
		if item.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		digest, err := FileSHA256(path)
		if err != nil {
			return err
		}
		entries = append(entries, treeEntry{Path: filepath.ToSlash(relative), SHA256: digest, Executable: info.Mode().Perm()&0o111 != 0})
		return nil
	})
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, err
}

func CopyTree(source, destination string) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(source); statErr != nil || !info.IsDir() {
		return fmt.Errorf("evaluation repository source must be a directory")
	}
	if err = os.Mkdir(destination, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(source, func(path string, item fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == source {
			return nil
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !item.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("evaluation repository contains a link or special file: %s", path)
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if item.IsDir() {
			return os.Mkdir(target, 0o700)
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o600)
		if info.Mode().Perm()&0o111 != 0 {
			mode = 0o700
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		closeInputErr, closeOutputErr := input.Close(), output.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeInputErr != nil {
			return closeInputErr
		}
		return closeOutputErr
	})
}

func ChangedPaths(before, after []treeEntry) []string {
	left, right := map[string]treeEntry{}, map[string]treeEntry{}
	for _, entry := range before {
		left[entry.Path] = entry
	}
	for _, entry := range after {
		right[entry.Path] = entry
	}
	paths := map[string]bool{}
	for path, entry := range left {
		other, exists := right[path]
		if !exists || other != entry {
			paths[path] = true
		}
	}
	for path, entry := range right {
		other, exists := left[path]
		if !exists || other != entry {
			paths[path] = true
		}
	}
	return sortedKeys(paths)
}

func ForbiddenChanges(changed, allowed []string) []string {
	if len(allowed) == 0 {
		return nil
	}
	forbidden := []string{}
	for _, path := range changed {
		permitted := false
		for _, prefix := range allowed {
			prefix = strings.TrimSuffix(filepath.ToSlash(prefix), "/")
			permitted = path == prefix || strings.HasPrefix(path, prefix+"/")
		}
		if !permitted {
			forbidden = append(forbidden, "path:"+path)
		}
	}
	return forbidden
}
