package names

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		kind Kind
		name string
		ok   bool
	}{
		{Workspace, "PAY-123", true},
		{Workspace, "epic-payments", true},
		{Workspace, "v1.2_rc", true},
		{Workspace, "", false},
		{Workspace, "epic/payments", false},
		{Workspace, `epic\payments`, false},
		{Workspace, "has space", false},
		{Workspace, ".hidden", false},
		{Workspace, "trailing.", false},
		{Workspace, "..", false},
		{Workspace, "CON", false},
		{Workspace, "nul.txt", false},
		{Workspace, "com7", false},
		{Workspace, "console", true},
		{Workspace, "café", false},
		{Workspace, strings.Repeat("a", MaxNameLen), true},
		{Workspace, strings.Repeat("a", MaxNameLen+1), false},
		{Repo, "core", true},
		{Repo, "runtime", false},
		{Repo, "Runtime", false},
		{Runtime, "runtime", true},
	}
	for _, tt := range tests {
		err := Validate(tt.kind, tt.name)
		if (err == nil) != tt.ok {
			t.Errorf("Validate(%s, %q) = %v, want ok=%v", tt.kind, tt.name, err, tt.ok)
		}
		if err != nil && !errors.Is(err, ErrInvalidName) {
			t.Errorf("error %v does not wrap ErrInvalidName", err)
		}
	}
}

func TestIsWindowsReserved(t *testing.T) {
	reserved := []string{"CON", "con", "Prn", "AUX", "NUL", "nul.tar.gz", "COM1", "lpt9", "COM0", "COM¹", "CONIN$", "con .txt"}
	for _, n := range reserved {
		if !IsWindowsReserved(n) {
			t.Errorf("%q should be reserved", n)
		}
	}
	free := []string{"CONS", "icon", "COM10", "LPT", "nul-thing", "x.con", "COMA"}
	for _, n := range free {
		if IsWindowsReserved(n) {
			t.Errorf("%q should not be reserved", n)
		}
	}
}

func TestEncodeBranch(t *testing.T) {
	tests := []struct{ branch, folder string }{
		{"develop", "develop"},
		{"feature/PAY-123", "feature+PAY-123"},
		{"epic/payments/v2", "epic+payments+v2"},
		{"a+b", "a%2Bb"},
		{"100%", "100%25"},
		{"what?", "what%3F"},
		{`a"b|c`, "a%22b%7Cc"},
		{"release.", "release%2E"},
		{"con", "%63on"},
		{"feature/con", "feature+con"},
		{"nul.x", "%6Eul.x"},
		{"üñí/cødé", "üñí+cødé"},
		{"tab\there", "tab%09here"},
	}
	for _, tt := range tests {
		got := EncodeBranch(tt.branch)
		if got != tt.folder {
			t.Errorf("EncodeBranch(%q) = %q, want %q", tt.branch, got, tt.folder)
		}
		back, err := DecodeBranch(got)
		if err != nil || back != tt.branch {
			t.Errorf("DecodeBranch(%q) = %q, %v; want %q", got, back, err, tt.branch)
		}
	}
}

func TestDecodeBranchErrors(t *testing.T) {
	for _, s := range []string{"bad%", "bad%4", "bad%zz", "%G0"} {
		if _, err := DecodeBranch(s); err == nil {
			t.Errorf("DecodeBranch(%q) should fail", s)
		}
	}
	// Lower-case hex is accepted on input.
	if b, err := DecodeBranch("a%2bb"); err != nil || b != "a+b" {
		t.Errorf("lower-case hex: %q, %v", b, err)
	}
}

func TestCaseClash(t *testing.T) {
	if !CaseClash("Feature/x", "feature/x") {
		t.Error("expected clash")
	}
	if CaseClash("feature/x", "feature/x") {
		t.Error("same branch is not a clash")
	}
	if CaseClash("feature/x", "feature/y") {
		t.Error("different branches don't clash")
	}
}

// isSafeFolderName checks the encoded name is valid on every OS.
func isSafeFolderName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == '/' || needsEscape(b) && b != '%' && b != '+' {
			return false
		}
	}
	last := s[len(s)-1]
	return last != '.' && last != ' ' && !IsWindowsReserved(s)
}

func FuzzEncodeBranch(f *testing.F) {
	for _, s := range []string{"develop", "feature/x", "a+b%c", "con", "x.", "nul.a/b", "ä/ö"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, branch string) {
		// git refs can't be empty, "." / "..", or contain these; skip them.
		if branch == "" || branch == "." || branch == ".." || !utf8.ValidString(branch) {
			t.Skip()
		}
		enc := EncodeBranch(branch)
		dec, err := DecodeBranch(enc)
		if err != nil || dec != branch {
			t.Fatalf("round trip %q -> %q -> %q (%v)", branch, enc, dec, err)
		}
		if !strings.Contains(branch, "..") && !isSafeFolderName(enc) {
			t.Fatalf("unsafe folder name %q for %q", enc, branch)
		}
	})
}
