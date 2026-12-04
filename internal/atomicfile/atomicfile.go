// Package atomicfile replaces a file's content as a whole.
package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
)

// Write writes data to a temporary file beside filename and renames it
// into place, so that filename holds either the old content or the new. perm
// applies to a new file only; an existing one keeps its permissions. A symbolic
// link is followed. Something other than a regular file, a link to nothing, and a
// file in a directory that refuses new ones are written in place instead.
func Write(filename string, data []byte, perm os.FileMode) error {
	target, err := filepath.EvalSymlinks(filename)
	if err != nil {
		if _, lerr := os.Lstat(filename); lerr == nil {
			return os.WriteFile(filename, data, perm) // a link to nothing
		}
		target = filename
	}

	info, err := os.Stat(target)
	exists := err == nil
	switch {
	case exists && !info.Mode().IsRegular():
		return os.WriteFile(filename, data, perm)
	case exists:
		// A rename would succeed even where the file itself may not be written.
		f, err := os.OpenFile(target, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		perm = info.Mode().Perm()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	tmp, err := createTemp(target, perm)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return os.WriteFile(filename, data, perm)
		}
		return err
	}
	if err := replaceWith(tmp, target, data, perm, exists); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// replaceWith fills tmp, makes sure it is on disk, and renames it to target.
func replaceWith(tmp *os.File, target string, data []byte, perm os.FileMode, exists bool) error {
	_, err := tmp.Write(data)
	if err == nil && exists {
		// The umask applies to a new file, not to permissions being kept.
		err = tmp.Chmod(perm)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// createTemp creates a new file beside target. Unlike os.CreateTemp it takes the
// permissions, so that the umask applies to them as it would to target.
func createTemp(target string, perm os.FileMode) (*os.File, error) {
	dir, base := filepath.Split(target)
	for try := 0; ; try++ {
		name := filepath.Join(dir, fmt.Sprintf(".%s.%08x.tmp", base, rand.Uint32()))
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, fs.ErrExist) && try < 100 {
			continue
		}
		return f, err
	}
}
