package pathsafe

import (
	"fmt"
	"path/filepath"
	"strings"
)

func Resolve(root, requested string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolved := filepath.Clean(filepath.Join(root, requested))
	if !strings.HasPrefix(resolved, root) {
		return "", fmt.Errorf("path escapes root")
	}
	return resolved, nil
}
