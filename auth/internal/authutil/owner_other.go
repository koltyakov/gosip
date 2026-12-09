//go:build !unix

package authutil

import "os"

// Unix ownership and permission bits are not available on these platforms.
func owned(os.FileInfo) bool { return true }
