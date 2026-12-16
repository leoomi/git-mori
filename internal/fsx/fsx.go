// Package fsx creates, inspects and removes the directory links that make
// up a workspace: symbolic links everywhere, and directory junctions on
// Windows when symlinks aren't permitted.
//
// Safety rules: nothing here ever deletes through a link, and a real
// directory or file is never replaced by a link.
package fsx

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Kind is a type of directory link.
type Kind int

const (
	Symlink  Kind = iota + 1
	Junction      // Windows only
)

func (k Kind) String() string {
	switch k {
	case Symlink:
		return "symlink"
	case Junction:
		return "junction"
	}
	return fmt.Sprintf("Kind(%d)", int(k))
}

var (
	// ErrNotLink means a path exists but is a real file or directory.
	ErrNotLink = errors.New("not a link")
	// ErrSymlinkPrivilege means Windows refused to create a symlink because
	// Developer Mode is off and the process is not elevated.
	ErrSymlinkPrivilege = errors.New("creating symbolic links is not permitted: enable Developer Mode (Settings > System > For developers) or run as administrator")
	// ErrJunctionUnsupported means junctions were requested on a non-Windows OS.
	ErrJunctionUnsupported = errors.New("directory junctions are only available on Windows")
	// ErrJunctionTarget means the target can't be reached by a junction
	// (junctions only point at local volumes).
	ErrJunctionTarget = errors.New("junctions can only point at local directories (not network shares)")
	// ErrTargetNotDir means the link target is missing or not a directory.
	ErrTargetNotDir = errors.New("link target is not an existing directory")
)

// Create makes link point at target. For a symlink, target is stored as
// given and may be relative to link's directory. A junction always stores
// an absolute path. The target must be an existing directory, and nothing
// may exist at link yet.
func Create(link, target string, kind Kind) error {
	abs := resolve(link, target)
	fi, err := os.Stat(abs)
	if err != nil || !fi.IsDir() {
		return &os.LinkError{Op: kind.String(), Old: target, New: link, Err: ErrTargetNotDir}
	}
	switch kind {
	case Symlink:
		return createSymlink(link, target)
	case Junction:
		return createJunction(link, abs)
	}
	return fmt.Errorf("fsx: unknown link kind %v", kind)
}

// Replace makes link point at target, creating it if missing. An existing
// link is replaced (atomically on Unix). A real file or directory at link
// is never touched: Replace returns ErrNotLink instead.
func Replace(link, target string, kind Kind) error {
	isLink, err := IsLink(link)
	if err != nil {
		return err
	}
	if !isLink {
		if _, err := os.Lstat(link); err == nil {
			return &fs.PathError{Op: "replace", Path: link, Err: ErrNotLink}
		}
		return Create(link, target, kind)
	}
	return replaceLink(link, target, kind)
}

// Remove deletes the link itself, never its target. A missing path is
// not an error. A real file or directory returns ErrNotLink.
func Remove(link string) error {
	isLink, err := IsLink(link)
	if err != nil {
		return err
	}
	if !isLink {
		if _, err := os.Lstat(link); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return &fs.PathError{Op: "remove", Path: link, Err: ErrNotLink}
	}
	return os.Remove(link)
}

// Target returns what the link stores (relative or absolute).
func Target(link string) (string, error) {
	isLink, err := IsLink(link)
	if err != nil {
		return "", err
	}
	if !isLink {
		return "", &fs.PathError{Op: "readlink", Path: link, Err: ErrNotLink}
	}
	return os.Readlink(link)
}

// PointsTo reports whether link is a link whose target resolves to the
// same path as target (which may be relative to link's directory).
func PointsTo(link, target string) (bool, error) {
	got, err := Target(link)
	if err != nil {
		return false, err
	}
	return SamePath(resolve(link, got), resolve(link, target)), nil
}

// RemoveTree deletes a directory tree without ever following links:
// links inside it are removed as links, their targets are left alone.
func RemoveTree(path string) error {
	isLink, err := IsLink(path)
	if err != nil {
		return err
	}
	if isLink {
		return os.Remove(path)
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := RemoveTree(filepath.Join(path, e.Name())); err != nil {
				return err
			}
		}
	}
	err = os.Remove(path)
	if err != nil && runtime.GOOS == "windows" {
		// Read-only files (common in .git/objects) can't be deleted on Windows.
		if os.Chmod(path, 0o666) == nil {
			err = os.Remove(path)
		}
	}
	return err
}

// ProbeSymlink checks whether directory symlinks can be created in dir.
// It returns nil, ErrSymlinkPrivilege, or another error.
func ProbeSymlink(dir string) error {
	tmp, err := os.MkdirTemp(dir, ".mori-probe-")
	if err != nil {
		return err
	}
	defer RemoveTree(tmp)
	target := filepath.Join(tmp, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		return err
	}
	return createSymlink(filepath.Join(tmp, "link"), "target")
}

// SamePath compares cleaned paths, ignoring case on Windows and macOS.
func SamePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// resolve returns target as an absolute path, interpreting a relative
// target against link's directory.
func resolve(link, target string) string {
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	dir := filepath.Dir(link)
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return filepath.Join(dir, target)
}
