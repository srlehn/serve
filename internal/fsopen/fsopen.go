// Package fsopen opens the files of an fs.FS without following symlinks to
// directories. It stands apart from filebrowser, so that a program in a browser
// can pack a folder without the HTTP server's code.
package fsopen

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// ErrSymlinkDirectory reports an attempted traversal through a symlink whose
// target is a directory.
var ErrSymlinkDirectory = errors.New(`symlink directories are not served`)

// Open opens name after rejecting directory symlinks in every path component.
// The root directory is named "." as required by fs.FS.
func Open(files fs.FS, name string) (fs.File, fs.FileInfo, error) {
	if files == nil || !fs.ValidPath(name) {
		return nil, nil, fs.ErrInvalid
	}
	if err := RejectSymlinkDirectories(files, name); err != nil {
		return nil, nil, err
	}
	f, err := files.Open(name)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// RejectSymlinkDirectories returns ErrSymlinkDirectory if a component of name is
// a symlink to a directory, or an error if there is no such name.
func RejectSymlinkDirectories(files fs.FS, name string) error {
	if name == `.` {
		return nil
	}
	components := strings.Split(name, `/`)
	parent := `.`
	for i, component := range components {
		entries, err := fs.ReadDir(files, parent)
		if err != nil {
			return err
		}
		index := sort.Search(len(entries), func(i int) bool {
			return entries[i].Name() >= component
		})
		if index == len(entries) || entries[index].Name() != component {
			return fs.ErrNotExist
		}
		entry := entries[index]
		current := path.Join(parent, component)
		if entry.Type()&fs.ModeSymlink != 0 {
			if i != len(components)-1 {
				return fmt.Errorf("%w: %s", ErrSymlinkDirectory, current)
			}
			target, err := fs.Stat(files, current)
			if err != nil {
				return err
			}
			if target.IsDir() {
				return fmt.Errorf("%w: %s", ErrSymlinkDirectory, current)
			}
		}
		parent = current
	}
	return nil
}
