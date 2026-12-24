//go:build unix

package unixarchive

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Reading a file or a directory can move its access time, so an archive
// that held it would differ from the one before, and with it the
// identity of a transfer that goes on over several requests.
func TestArchiveOfAnUntouchedTreeStaysTheSame(t *testing.T) {
	directory := t.TempDir()
	tree := filepath.Join(directory, "tree")
	if err := os.Mkdir(tree, 0o750); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(tree, "file")
	if err := os.WriteFile(file, []byte("content"), 0o640); err != nil {
		t.Fatal(err)
	}
	// an access time before the modification time moves on the next
	// read even where the file system updates it rarely
	for _, name := range []string{file, tree} {
		if err := os.Chtimes(name, time.Unix(1e9, 0), time.Unix(1.1e9, 0)); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var archives [2]bytes.Buffer
	for i := range archives {
		source, err := New(root.FS(), "tree", Options{OSRoot: root})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := source.WriteTo(t.Context(), &archives[i]); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(archives[0].Bytes(), archives[1].Bytes()) {
		t.Error("two archives of an untouched tree differ")
	}
}

func TestArchiveUnixEntries(t *testing.T) {
	directory := t.TempDir()
	tree := filepath.Join(directory, "tree")
	if err := os.Mkdir(tree, 0o750); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(tree, "a-original")
	if err := os.WriteFile(original, []byte("linked"), 0o651); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(original, filepath.Join(tree, "b-hardlink")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink("a-original", filepath.Join(tree, "link")); err != nil {
		t.Skip(err)
	}
	if err := syscall.Mkfifo(filepath.Join(tree, "pipe"), 0o620); err != nil {
		t.Skip(err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	source, err := New(root.FS(), "tree", Options{RootName: "bundle", OSRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	members, report := unpack(t, source)
	if report.WarningCount() != 0 {
		t.Fatalf("unexpected warnings: %+v", report)
	}
	if header := members["bundle/link"].header; header.Typeflag != tar.TypeSymlink || header.Linkname != "a-original" {
		t.Fatalf("bad symlink header: %+v", header)
	}
	if header := members["bundle/b-hardlink"].header; header.Typeflag != tar.TypeLink || header.Linkname != "bundle/a-original" {
		t.Fatalf("bad hardlink header: %+v", header)
	}
	if header := members["bundle/pipe"].header; header.Typeflag != tar.TypeFifo {
		t.Fatalf("bad FIFO header: %+v", header)
	}
	var stat syscall.Stat_t
	if err := syscall.Lstat(original, &stat); err != nil {
		t.Fatal(err)
	}
	header := members["bundle/a-original"].header
	if header.Uid != int(stat.Uid) || header.Gid != int(stat.Gid) || !header.AccessTime.IsZero() || header.ChangeTime.IsZero() {
		t.Fatalf("Unix metadata was not preserved: %+v", header)
	}

	var archive bytes.Buffer
	if _, err := source.WriteTo(t.Context(), &archive); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	report, err = extractTo(t, folder, archive.Bytes(), ExtractLimits{})
	if err != nil || report.WarningCount() != 2 {
		t.Fatalf("extracted with %+v, %v, want warnings for the symbolic link and the pipe", report, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(folder, "bundle")); len(entries) != 2 {
		t.Errorf("extracted %v, want the file and its hard link", entries)
	}
	if got, err := os.ReadFile(filepath.Join(folder, "bundle", "b-hardlink")); err != nil || string(got) != "linked" {
		t.Errorf("the hard link holds %q, %v", got, err)
	}
}
