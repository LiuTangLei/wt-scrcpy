package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func verifiedServer(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, 4<<20))
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != serverSHA256 {
		return nil, fmt.Errorf("SHA-256 mismatch, expected wt-scrcpy capture server %s", serverName)
	}
	return b, nil
}

func readServer(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return verifiedServer(f)
}

// Never look for executable Android code in an arbitrary working directory.
// An explicit path or an installed release file must pass verification as-is.
func loadServer(path string) ([]byte, error) {
	if path == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(filepath.Dir(exe), serverName)
	}
	return readServer(path)
}

func writeTempServer(dir string, b []byte) (string, error) {
	f, err := os.CreateTemp(dir, "wt-scrcpy-*.jar")
	if err != nil {
		return "", err
	}
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
