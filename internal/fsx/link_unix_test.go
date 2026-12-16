//go:build !windows

package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestJunctionUnsupported(t *testing.T) {
	root := fixture(t)
	err := Create(filepath.Join(root, "ws", "j"), filepath.Join(root, "target-a"), Junction)
	if !errors.Is(err, ErrJunctionUnsupported) {
		t.Fatalf("want ErrJunctionUnsupported, got %v", err)
	}
}

func TestProbeSymlinkUnix(t *testing.T) {
	dir := t.TempDir()
	if err := ProbeSymlink(dir); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("probe left %d entries behind", len(entries))
	}
}
