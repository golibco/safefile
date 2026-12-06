// Package safefile opens user-named files without letting the name escape a
// base directory.
//
// It is the filesystem half of safe file handling. For parsing and writing
// CSV safely, see the [github.com/golibco/safefile/csv] package.
package safefile

import (
	"errors"
	"fmt"
	"os"
)

// ErrNotRegular is returned by [Open] when name refers to something other
// than a regular file, such as a directory, device, FIFO or socket.
var ErrNotRegular = errors.New("safefile: not a regular file")

// Open opens the named file for reading, like [os.Open], but resolves name
// inside dir using [os.Root]. A name that would leave dir, through "..",
// an absolute path or a symlink pointing outside dir, returns an error
// instead of a file.
//
// Open also refuses anything that is not a regular file, so a name such as
// a FIFO or a device cannot block or stream forever.
//
// os.Root stops traversal out of dir; it does not stop access to other files
// inside dir. Store uploads under names you generate, not names users choose.
func Open(dir, name string) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	// Files opened through a Root stay valid after the Root is closed.
	defer root.Close()

	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("open %s: %w", name, ErrNotRegular)
	}
	return f, nil
}
