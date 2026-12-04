package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFailureKeepsOld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	// Closing the temporary file beforehand makes every write to it fail.
	tmp, err := createTemp(path, 0644)
	if err != nil {
		t.Fatal(err)
	}
	tmp.Close()
	if err := replaceWith(tmp, path, []byte("new"), 0644, true); err == nil {
		t.Error("no error")
	}
	os.Remove(tmp.Name())
	if got, _ := os.ReadFile(path); string(got) != "old" {
		t.Errorf("content = %q", got)
	}
}
