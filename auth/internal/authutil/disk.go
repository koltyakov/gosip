package authutil

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SafeComponent preserves existing filenames for ordinary hosts and client IDs.
func SafeComponent(value string) string {
	if strings.HasPrefix(value, "~") || !filepath.IsLocal(value) || strings.ContainsAny(value, `/\:*?"<>|`) || strings.HasSuffix(value, ".") || strings.HasSuffix(value, " ") || len(value) > 160 {
		return "~" + SecretHash(value)
	}
	return value
}

// CachePath prefers the historical temporary directory. Never chmod or use a
// directory owned by another user, or follow a symlink at the cache location.
func CachePath(name string) (string, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return "", fmt.Errorf("invalid cache filename %q", name)
	}
	dir := filepath.Join(os.TempDir(), "gosip")
	if err := privateDir(dir); err != nil {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(base, 0700); err != nil {
			return "", err
		}
		dir = filepath.Join(base, "gosip")
		if err := privateDir(dir); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, name), nil
}

func privateDir(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	f, err := openPrivate(dir, true, 0700)
	if err != nil {
		return err
	}
	return f.Close()
}

func openPrivate(path string, directory bool, mode os.FileMode) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) || !owned(info) {
		return nil, fmt.Errorf("unsafe credential cache: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err == nil && (!os.SameFile(info, actual) || !owned(actual)) {
		err = fmt.Errorf("credential cache changed: %s", path)
	}
	if err == nil && runtime.GOOS != "windows" && actual.Mode().Perm() != mode {
		err = f.Chmod(mode)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func ReadCacheFile(path string) ([]byte, error) {
	f, err := openPrivate(path, false, 0600)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

// WriteCacheFile writes a credential to a path returned by CachePath.
// The file is replaced atomically, existing files (including wider permission
// ones written by older versions) are replaced with a 0600 file.
func WriteCacheFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*") // created with 0600
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op after a successful rename

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
