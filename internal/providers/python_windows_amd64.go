//go:build portable

package providers

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

//go:embed python-win-amd64.zip
var pythonZip []byte

const googleHelperName = "Bundled Google AI Mode runtime"
const googleImportError = "bundled Google AI Mode runtime is incomplete. Clear the Fusion runtime cache in %LOCALAPPDATA% and relaunch"

var runtimeName = sync.OnceValue(func() string {
	return fmt.Sprintf("python-%x", sha256.Sum256(pythonZip))
})

// Publish a complete, version-specific directory atomically. Concurrent launches
// may race to extract the same bundle, but never execute a half-written runtime.
func googlePython() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate user cache: %w", err)
	}
	base = filepath.Join(base, "Fusion")
	dir := filepath.Join(base, runtimeName())
	python := filepath.Join(dir, "python.exe")
	if _, err := os.Stat(python); err == nil {
		return python, nil
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(base, ".unpack-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	if err := unpackRuntime(stage); err != nil {
		return "", fmt.Errorf("unpack Google AI Mode: %w", err)
	}
	if err := os.Rename(stage, dir); err != nil {
		if _, statErr := os.Stat(python); statErr != nil {
			return "", fmt.Errorf("install bundled runtime: %w", err)
		}
	}
	return python, nil
}

func unpackRuntime(dir string) error {
	zr, err := zip.NewReader(bytes.NewReader(pythonZip), int64(len(pythonZip)))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, item := range zr.File {
		path, err := filepath.Localize(item.Name)
		if err != nil {
			return err
		}
		if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		r, err := item.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return err
		}
		if err := root.WriteFile(path, data, 0600); err != nil {
			return err
		}
	}
	return nil
}
