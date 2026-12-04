package setay

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func onlyFile(t *testing.T, dir, name string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		t.Errorf("directory holds %v, want only %s", entries, name)
	}
}

func TestMarshalFileReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.setay")
	for _, n := range []int{1, 2} {
		if err := MarshalFile(path, map[string]int{"n": n}); err != nil {
			t.Fatal(err)
		}
		var out map[string]int
		if err := UnmarshalFile(path, &out); err != nil || out["n"] != n {
			t.Errorf("got %v, %v", out, err)
		}
	}
	onlyFile(t, dir, "a.setay")
}

func TestMarshalFileFailureKeepsOld(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.setay")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := MarshalFile(path, map[[1]int]int{{1}: 1}); err == nil {
		t.Error("no error")
	}
	if got, _ := os.ReadFile(path); string(got) != "old" {
		t.Errorf("content = %q", got)
	}
	onlyFile(t, dir, "a.setay")
}

func TestMarshalFileReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write anything")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a.setay")
	if err := os.WriteFile(path, []byte("old"), 0444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0644)
	if err := MarshalFile(path, map[string]int{"n": 1}); err == nil {
		t.Error("overwrote a read-only file")
	}
	onlyFile(t, dir, "a.setay")
}

func TestMarshalFilePerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}
	path := filepath.Join(t.TempDir(), "a.setay")
	for _, perm := range []os.FileMode{0600, 0644} { // the second keeps the first's
		if err := MarshalFilePerm(path, map[string]int{"n": 1}, perm); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
			t.Errorf("perm = %v, %v", info.Mode(), err)
		}
	}
}

func TestMarshalFileSymlink(t *testing.T) {
	dir := t.TempDir()
	path, link := filepath.Join(dir, "a.setay"), filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	for _, n := range []int{1, 2} { // first through a link to nothing
		if err := MarshalFile(link, map[string]int{"n": n}); err != nil {
			t.Fatal(err)
		}
		var out map[string]int
		if err := UnmarshalFile(path, &out); err != nil || out["n"] != n {
			t.Errorf("got %v, %v", out, err)
		}
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
}
