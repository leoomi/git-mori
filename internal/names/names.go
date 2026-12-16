// Package names validates user-chosen names and maps branch names to
// folder names that are valid on Windows, macOS and Linux.
package names

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Kind is what a name refers to; it only changes error messages and the
// reserved-name rules.
type Kind string

const (
	Workspace Kind = "workspace"
	Repo      Kind = "repo"
	Runtime   Kind = "runtime"
)

// MaxNameLen keeps folder names short; Windows paths get long quickly.
const MaxNameLen = 64

// ReservedRepoNames are entries a workspace folder already uses, so a
// repo can't take them.
var ReservedRepoNames = []string{"runtime"}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ErrInvalidName is wrapped by every validation error.
var ErrInvalidName = errors.New("invalid name")

// Validate checks a workspace, repo or runtime name.
func Validate(kind Kind, name string) error {
	fail := func(why string) error {
		return fmt.Errorf("%s name %q: %s: %w", kind, name, why, ErrInvalidName)
	}
	switch {
	case name == "":
		return fail("must not be empty")
	case len(name) > MaxNameLen:
		return fail(fmt.Sprintf("longer than %d characters", MaxNameLen))
	case !nameRE.MatchString(name):
		return fail("only letters, digits, '.', '_' and '-' are allowed")
	case strings.HasPrefix(name, "."):
		return fail("must not start with '.'")
	case strings.HasSuffix(name, "."):
		return fail("must not end with '.' (not allowed on Windows)")
	case IsWindowsReserved(name):
		return fail("reserved device name on Windows")
	}
	if kind == Repo {
		for _, r := range ReservedRepoNames {
			if strings.EqualFold(name, r) {
				return fail("reserved (used by workspace folders)")
			}
		}
	}
	return nil
}

var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true,
}

// IsWindowsReserved reports whether name is a Windows device name. Windows
// ignores everything from the first '.' and the case, so "nul.txt" and
// "Com1" are reserved too.
func IsWindowsReserved(name string) bool {
	base := strings.ToUpper(name)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimRight(base, " ")
	if windowsReserved[base] {
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		c := base[3]
		return c >= '0' && c <= '9'
	}
	// Superscript digits ¹²³ also count.
	for _, p := range []string{"COM", "LPT"} {
		if rest, ok := strings.CutPrefix(base, p); ok && (rest == "¹" || rest == "²" || rest == "³") {
			return true
		}
	}
	return false
}

// needsEscape reports whether byte b must be %-escaped in a folder name.
func needsEscape(b byte) bool {
	switch b {
	case '%', '+', '<', '>', ':', '"', '\\', '|', '?', '*':
		return true
	}
	return b < 0x20 || b == 0x7f
}

const hexDigits = "0123456789ABCDEF"

func escapeByte(sb *strings.Builder, b byte) {
	sb.WriteByte('%')
	sb.WriteByte(hexDigits[b>>4])
	sb.WriteByte(hexDigits[b&0x0f])
}

// EncodeBranch turns a branch name into a single folder name:
//
//   - '/' becomes '+';
//   - '%', '+', characters Windows forbids and control characters become %XX;
//   - a trailing '.' or ' ' is escaped (Windows strips them);
//   - a name Windows reserves (CON, nul.x, COM1, …) has its first byte escaped.
//
// The mapping is reversible with DecodeBranch, so different branches never
// share a folder (except names differing only in case on case-insensitive
// file systems; see CaseClash).
func EncodeBranch(branch string) string {
	var sb strings.Builder
	for i := 0; i < len(branch); i++ {
		b := branch[i]
		switch {
		case b == '/':
			sb.WriteByte('+')
		case needsEscape(b):
			escapeByte(&sb, b)
		default:
			sb.WriteByte(b)
		}
	}
	s := sb.String()
	if n := len(s); n > 0 && (s[n-1] == '.' || s[n-1] == ' ') {
		var t strings.Builder
		t.WriteString(s[:n-1])
		escapeByte(&t, s[n-1])
		s = t.String()
	}
	if IsWindowsReserved(s) {
		var t strings.Builder
		escapeByte(&t, s[0])
		t.WriteString(s[1:])
		s = t.String()
	}
	return s
}

// DecodeBranch reverses EncodeBranch.
func DecodeBranch(folder string) (string, error) {
	var sb strings.Builder
	for i := 0; i < len(folder); i++ {
		c := folder[i]
		switch c {
		case '+':
			sb.WriteByte('/')
		case '%':
			if i+2 >= len(folder) {
				return "", fmt.Errorf("folder name %q: truncated escape", folder)
			}
			hi, lo := unhex(folder[i+1]), unhex(folder[i+2])
			if hi < 0 || lo < 0 {
				return "", fmt.Errorf("folder name %q: bad escape %q", folder, folder[i:i+3])
			}
			sb.WriteByte(byte(hi<<4 | lo))
			i += 2
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String(), nil
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'A' && c <= 'F':
		return int(c - 'A' + 10)
	case c >= 'a' && c <= 'f':
		return int(c - 'a' + 10)
	}
	return -1
}

// CaseClash reports whether two different branches would map to folder
// names that a case-insensitive file system (Windows, macOS) treats as the
// same, e.g. "Feature/x" and "feature/x".
func CaseClash(branchA, branchB string) bool {
	a, b := EncodeBranch(branchA), EncodeBranch(branchB)
	return a != b && strings.EqualFold(a, b)
}
