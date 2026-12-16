//go:build windows

package fsx

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func createSymlink(link, target string) error {
	// Go passes SYMBOLIC_LINK_FLAG_ALLOW_UNPRIVILEGED_CREATE, which works
	// under Developer Mode, and sets the directory flag from the target.
	err := os.Symlink(target, link)
	if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
		return &os.LinkError{Op: "symlink", Old: target, New: link, Err: ErrSymlinkPrivilege}
	}
	return err
}

// createJunction makes an NTFS mount point (junction) at link pointing to
// the absolute local directory target. No special privilege is needed.
func createJunction(link, target string) error {
	if !filepath.IsAbs(target) || strings.HasPrefix(target, `\\`) {
		return &os.LinkError{Op: "junction", Old: target, New: link, Err: ErrJunctionTarget}
	}
	if err := os.Mkdir(link, 0o777); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(link)
		}
	}()

	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &os.LinkError{Op: "junction", Old: target, New: link, Err: err}
	}
	defer windows.CloseHandle(h)

	buf := mountPointBuffer(target)
	var n uint32
	err = windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &n, nil)
	if err != nil {
		return &os.LinkError{Op: "junction", Old: target, New: link, Err: err}
	}
	ok = true
	return nil
}

// mountPointBuffer builds a REPARSE_DATA_BUFFER for IO_REPARSE_TAG_MOUNT_POINT:
//
//	ULONG  ReparseTag; USHORT ReparseDataLength; USHORT Reserved;
//	USHORT SubstituteNameOffset, SubstituteNameLength;
//	USHORT PrintNameOffset, PrintNameLength;
//	WCHAR  PathBuffer[]  // "\??\C:\x" NUL "C:\x" NUL
func mountPointBuffer(target string) []byte {
	sub := utf16.Encode([]rune(`\??\` + target))
	print := utf16.Encode([]rune(target))
	path := make([]uint16, 0, len(sub)+len(print)+2)
	path = append(path, sub...)
	path = append(path, 0)
	path = append(path, print...)
	path = append(path, 0)

	dataLen := 8 + 2*len(path)
	buf := make([]byte, 8+dataLen)
	le := binary.LittleEndian
	le.PutUint32(buf[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	le.PutUint16(buf[4:], uint16(dataLen))
	le.PutUint16(buf[8:], 0)
	le.PutUint16(buf[10:], uint16(2*len(sub)))
	le.PutUint16(buf[12:], uint16(2*(len(sub)+1)))
	le.PutUint16(buf[14:], uint16(2*len(print)))
	for i, c := range path {
		le.PutUint16(buf[16+2*i:], c)
	}
	return buf
}

// reparseTag returns the reparse tag of path, or 0 if it isn't a reparse point.
func reparseTag(path string) (uint32, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	attrs, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	if !ok || attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return 0, nil
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var n uint32
	err = windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil)
	if errors.Is(err, windows.ERROR_NOT_A_REPARSE_POINT) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(buf), nil
}

// IsLink reports whether path is a symlink or a junction. Since Go 1.23,
// Lstat no longer marks junctions as ModeSymlink, so the reparse tag is
// checked directly. A missing path is not a link.
func IsLink(path string) (bool, error) {
	k, err := linkKind(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return k != 0, err
}

// LinkKind returns whether path is a symlink or a junction.
func LinkKind(path string) (Kind, error) {
	k, err := linkKind(path)
	if err != nil {
		return 0, err
	}
	if k == 0 {
		return 0, &fs.PathError{Op: "linkkind", Path: path, Err: ErrNotLink}
	}
	return k, nil
}

func linkKind(path string) (Kind, error) {
	tag, err := reparseTag(path)
	if err != nil {
		return 0, err
	}
	switch tag {
	case windows.IO_REPARSE_TAG_SYMLINK:
		return Symlink, nil
	case windows.IO_REPARSE_TAG_MOUNT_POINT:
		return Junction, nil
	}
	return 0, nil
}

// replaceLink can't be atomic on Windows: rename won't replace an existing
// directory link. Create the new link first under a temp name so a bad
// target fails before the old link is gone, then remove and rename.
func replaceLink(link, target string, kind Kind) error {
	tmp := link + ".mori-tmp"
	if ok, _ := IsLink(tmp); ok {
		os.Remove(tmp)
	}
	if err := Create(tmp, target, kind); err != nil {
		return err
	}
	if err := os.Remove(link); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, link)
}
