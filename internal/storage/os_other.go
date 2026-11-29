//go:build !unix

package storage

import "os"

// createFileSync opens or creates a file.
func createFileSync(file string) (*os.File, error) {
	return os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o644)
}

// syncDir does nothing on this platform.
func syncDir(file string) error { return nil }
