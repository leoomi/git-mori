//go:build !windows

package fsx

import (
	"errors"
	"io/fs"
	"os"
)

func createSymlink(link, target string) error {
	return os.Symlink(target, link)
}

func createJunction(link, target string) error {
	return &os.LinkError{Op: "junction", Old: target, New: link, Err: ErrJunctionUnsupported}
}

// IsLink reports whether path is a symlink. A missing path is not a link.
func IsLink(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return fi.Mode()&fs.ModeSymlink != 0, nil
}

// LinkKind returns the kind of link at path (always Symlink on Unix).
func LinkKind(path string) (Kind, error) {
	ok, err := IsLink(path)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, &fs.PathError{Op: "linkkind", Path: path, Err: ErrNotLink}
	}
	return Symlink, nil
}

// replaceLink swaps the link atomically: create a temp link, rename over.
func replaceLink(link, target string, kind Kind) error {
	tmp := link + ".mori-tmp"
	_ = os.Remove(tmp)
	if err := Create(tmp, target, kind); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
