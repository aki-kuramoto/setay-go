package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFmtFileKeepsPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.setay")
	src := "{a=1;}"
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	fmtFile(path)
	if got, _ := os.ReadFile(path); string(got) == src {
		t.Error("not formatted")
	}
	if got, _ := os.ReadFile(path + ".bak"); string(got) != src {
		t.Errorf("backup = %q", got)
	}
	for _, p := range []string{path, path + ".bak"} {
		info, err := os.Stat(p)
		if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
			t.Errorf("%s: %v, %v", p, info, err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("left over: %v", entries)
	}
}

func TestFmtFileLeavesInvalidUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.setay")
	src := "{a='\xff';}"
	if err := os.WriteFile(path, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	fmtFile(path)
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Errorf("rewritten to %q", got)
	}
}

func TestLimitError(t *testing.T) {
	long := "{ a = '" + strings.Repeat("A", MaxRepeatCount) + "'; }"
	if err := limitError(long, nil); !errors.Is(err, ErrRepeatLimitExceeded) {
		t.Errorf("long: %v", err)
	}
	deep := "{ a = " + strings.Repeat("[", 700) + strings.Repeat("]", 700) + "; }"
	if err := limitError(deep, nil); !errors.Is(err, ErrDepthLimitExceeded) {
		t.Errorf("deep: %v", err)
	}
	other := errors.New("other")
	if err := limitError("{ a = ; }", other); err != other {
		t.Errorf("other: %v", err)
	}
}
