package tool

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// savedImagePattern names the files SaveImage creates; they are PNG because clipboard images are.
const savedImagePattern = "clipboard-*.png"

// SpillDir is the per-user temp directory for spilled bash output and saved clipboard images.
func SpillDir() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf(spillDirFormat, os.Getuid()))
}

// openFile is a test hook: opening is where a FIFO swapped in after the regular-file check would block.
var openFile = os.Open

// IsImageFile reports whether path is a regular file whose first bytes sniff as a supported image.
// The file is checked before it is opened, since opening a FIFO blocks.
func IsImageFile(path string) bool {
	if checkRegular(path, path, false) != nil {
		return false
	}
	f, err := openFile(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	head, err := io.ReadAll(io.LimitReader(f, imageSniffLen))
	return err == nil && SniffImage(head) != ""
}

// ReadImageFile reads a regular image file for ProcessImage, refusing one over the size limit before reading it.
func ReadImageFile(path string) ([]byte, error) {
	if err := checkRegular(path, path, false); err != nil {
		return nil, err
	}
	f, err := openFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readCapped(f, f)
}

// readCapped reads the rest of the opened file f from r (f itself, or a reader that has
// consumed some of it), checking on the open descriptor that it is a regular file within the limit.
func readCapped(f *os.File, r io.Reader) ([]byte, error) {
	fi, err := f.Stat()
	switch {
	case err != nil:
		return nil, err
	case !fi.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a regular file", f.Name())
	case fi.Size() > imageMaxFileSize:
		return nil, errImageTooLarge(fi.Size())
	}
	return io.ReadAll(io.LimitReader(r, imageMaxFileSize+1))
}

// SaveImage writes data to a new file (mode 0600) in dir, which is created private like
// the spill directory, and returns its path.
func SaveImage(dir string, data []byte) (string, error) {
	err := os.MkdirAll(dir, spillDirMode)
	if err == nil {
		err = checkPrivateDir(dir)
	}
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, savedImagePattern)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
