package utils

import (
	"path"
	"path/filepath"
	"runtime"
)

// ResolveCnfgPath : resolves config path (for auth strategy tests only)
// Relative paths are resolved against the repository root, absolute paths are kept as is
func ResolveCnfgPath(relativePath string) string {
	if filepath.IsAbs(relativePath) {
		return relativePath
	}
	_, filename, _, _ := runtime.Caller(1)
	return path.Join(path.Dir(filename), "../..", relativePath)
}
