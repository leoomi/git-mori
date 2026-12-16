package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// kinds returns the link kinds to test on this OS. On Windows symlinks are
// skipped when the process lacks the privilege.
func kinds(t *testing.T) []Kind {
	t.Helper()
	ks := []Kind{}
	if err := ProbeSymlink(t.TempDir()); err == nil {
		ks = append(ks, Symlink)
	} else if !errors.Is(err, ErrSymlinkPrivilege) {
		t.Fatalf("probe: %v", err)
	} else {
		t.Log("symlinks not permitted; testing junctions only")
	}
	if runtime.GOOS == "windows" {
		ks = append(ks, Junction)
	}
	if len(ks) == 0 {
		t.Skip("no link kind available")
	}
	return ks
}

// fixture: root/target-a/file.txt, root/target-b/, root/ws/
func fixture(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	for _, d := range []string{"target-a", "target-b", "ws"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "target-a", "file.txt"), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s should exist: %v", path, err)
	}
}

func TestLinkLifecycle(t *testing.T) {
	for _, k := range kinds(t) {
		t.Run(k.String(), func(t *testing.T) {
			root := fixture(t)
			link := filepath.Join(root, "ws", "core")
			rel := filepath.Join("..", "target-a")

			if err := Create(link, rel, k); err != nil {
				t.Fatal(err)
			}
			if ok, err := IsLink(link); err != nil || !ok {
				t.Fatalf("IsLink = %v, %v", ok, err)
			}
			if got, err := LinkKind(link); err != nil || got != k {
				t.Fatalf("LinkKind = %v, %v", got, err)
			}
			// Reading through the link works.
			if data, err := os.ReadFile(filepath.Join(link, "file.txt")); err != nil || string(data) != "keep me" {
				t.Fatalf("read through link: %q, %v", data, err)
			}
			for _, target := range []string{rel, filepath.Join(root, "target-a")} {
				if ok, err := PointsTo(link, target); err != nil || !ok {
					t.Fatalf("PointsTo(%q) = %v, %v", target, ok, err)
				}
			}
			if ok, _ := PointsTo(link, filepath.Join("..", "target-b")); ok {
				t.Fatal("PointsTo target-b should be false")
			}

			// Creating again fails: something already exists.
			if err := Create(link, rel, k); err == nil {
				t.Fatal("Create over an existing link should fail")
			}

			// Replace re-points it.
			if err := Replace(link, filepath.Join("..", "target-b"), k); err != nil {
				t.Fatal(err)
			}
			if ok, err := PointsTo(link, filepath.Join(root, "target-b")); err != nil || !ok {
				t.Fatalf("after Replace PointsTo = %v, %v", ok, err)
			}
			if _, err := os.Lstat(link + ".mori-tmp"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("temp link left behind")
			}

			// Remove deletes the link only.
			if err := Remove(link); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("link still exists")
			}
			mustExist(t, filepath.Join(root, "target-a", "file.txt"))
			mustExist(t, filepath.Join(root, "target-b"))

			// Removing a missing link is fine.
			if err := Remove(link); err != nil {
				t.Fatalf("Remove(missing) = %v", err)
			}
		})
	}
}

func TestReplaceCreatesWhenMissing(t *testing.T) {
	for _, k := range kinds(t) {
		t.Run(k.String(), func(t *testing.T) {
			root := fixture(t)
			link := filepath.Join(root, "ws", "core")
			if err := Replace(link, filepath.Join(root, "target-a"), k); err != nil {
				t.Fatal(err)
			}
			if ok, _ := IsLink(link); !ok {
				t.Fatal("not a link")
			}
		})
	}
}

func TestReplaceKeepsOldLinkOnBadTarget(t *testing.T) {
	for _, k := range kinds(t) {
		t.Run(k.String(), func(t *testing.T) {
			root := fixture(t)
			link := filepath.Join(root, "ws", "core")
			if err := Create(link, filepath.Join(root, "target-a"), k); err != nil {
				t.Fatal(err)
			}
			if err := Replace(link, filepath.Join(root, "missing"), k); !errors.Is(err, ErrTargetNotDir) {
				t.Fatalf("want ErrTargetNotDir, got %v", err)
			}
			if ok, _ := PointsTo(link, filepath.Join(root, "target-a")); !ok {
				t.Fatal("old link should be untouched")
			}
		})
	}
}

func TestNeverTouchesRealFiles(t *testing.T) {
	root := fixture(t)
	dir := filepath.Join(root, "target-a")
	file := filepath.Join(dir, "file.txt")
	k := kinds(t)[0]

	for _, p := range []string{dir, file} {
		if ok, err := IsLink(p); err != nil || ok {
			t.Errorf("IsLink(%s) = %v, %v", p, ok, err)
		}
		if err := Remove(p); !errors.Is(err, ErrNotLink) {
			t.Errorf("Remove(%s) = %v, want ErrNotLink", p, err)
		}
		if err := Replace(p, filepath.Join(root, "target-b"), k); !errors.Is(err, ErrNotLink) {
			t.Errorf("Replace(%s) = %v, want ErrNotLink", p, err)
		}
		if _, err := Target(p); !errors.Is(err, ErrNotLink) {
			t.Errorf("Target(%s) = %v, want ErrNotLink", p, err)
		}
		if _, err := LinkKind(p); !errors.Is(err, ErrNotLink) {
			t.Errorf("LinkKind(%s) = %v, want ErrNotLink", p, err)
		}
	}
	mustExist(t, file)
}

func TestIsLinkMissing(t *testing.T) {
	ok, err := IsLink(filepath.Join(t.TempDir(), "nope"))
	if ok || err != nil {
		t.Fatalf("IsLink(missing) = %v, %v", ok, err)
	}
}

func TestCreateRequiresDirectoryTarget(t *testing.T) {
	root := fixture(t)
	k := kinds(t)[0]
	link := filepath.Join(root, "ws", "x")
	for _, target := range []string{filepath.Join(root, "missing"), filepath.Join(root, "target-a", "file.txt")} {
		if err := Create(link, target, k); !errors.Is(err, ErrTargetNotDir) {
			t.Errorf("Create -> %s: %v, want ErrTargetNotDir", target, err)
		}
	}
}

func TestRemoveTreeDoesNotFollowLinks(t *testing.T) {
	for _, k := range kinds(t) {
		t.Run(k.String(), func(t *testing.T) {
			root := fixture(t)
			ws := filepath.Join(root, "ws", "PAY-1")
			os.MkdirAll(filepath.Join(ws, "sub"), 0o755)
			os.WriteFile(filepath.Join(ws, "sub", "f"), []byte("x"), 0o444) // read-only
			if err := Create(filepath.Join(ws, "core"), filepath.Join(root, "target-a"), k); err != nil {
				t.Fatal(err)
			}
			if err := RemoveTree(ws); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(ws); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("tree still exists")
			}
			mustExist(t, filepath.Join(root, "target-a", "file.txt"))

			// RemoveTree on a link removes only the link.
			link := filepath.Join(root, "ws", "l")
			Create(link, filepath.Join(root, "target-a"), k)
			if err := RemoveTree(link); err != nil {
				t.Fatal(err)
			}
			mustExist(t, filepath.Join(root, "target-a", "file.txt"))
			if err := RemoveTree(filepath.Join(root, "missing")); err != nil {
				t.Fatalf("RemoveTree(missing) = %v", err)
			}
		})
	}
}

func TestSamePath(t *testing.T) {
	if !SamePath("a/b/../c", "a/c") {
		t.Error("cleaned paths should match")
	}
	caseInsensitive := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	if SamePath("A/b", "a/B") != caseInsensitive {
		t.Errorf("case handling wrong for %s", runtime.GOOS)
	}
}

func TestKindString(t *testing.T) {
	if Symlink.String() != "symlink" || Junction.String() != "junction" || Kind(9).String() != "Kind(9)" {
		t.Error("unexpected String()")
	}
}
