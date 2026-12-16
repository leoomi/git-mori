//go:build windows

package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestJunctionNeedsAbsoluteLocalTarget(t *testing.T) {
	root := fixture(t)
	link := filepath.Join(root, "ws", "j")
	// Relative targets are resolved against the link's folder.
	if err := Create(link, filepath.Join("..", "target-a"), Junction); err != nil {
		t.Fatal(err)
	}
	got, err := Target(link)
	if err != nil || !filepath.IsAbs(got) {
		t.Fatalf("junction target = %q, %v (want absolute)", got, err)
	}
	if !SamePath(got, filepath.Join(root, "target-a")) {
		t.Fatalf("junction target = %q", got)
	}
	// Network shares are refused before touching the disk.
	err = createJunction(filepath.Join(root, "ws", "unc"), `\\server\share\dir`)
	if !errors.Is(err, ErrJunctionTarget) {
		t.Fatalf("want ErrJunctionTarget, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "ws", "unc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed junction left a folder behind")
	}
}

func TestJunctionNotSymlinkMode(t *testing.T) {
	// Documents why IsLink can't rely on ModeSymlink: Go 1.23+ reports
	// junctions as irregular, not as symlinks.
	root := fixture(t)
	link := filepath.Join(root, "ws", "j")
	if err := Create(link, filepath.Join(root, "target-a"), Junction); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("junction Lstat mode: %v", fi.Mode())
	if ok, _ := IsLink(link); !ok {
		t.Fatal("IsLink must detect junctions")
	}
}
