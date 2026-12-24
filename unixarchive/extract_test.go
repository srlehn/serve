package unixarchive

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/srlehn/serve/internal/payload"
)

func compressed(t *testing.T, archive []byte) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	return encoder.EncodeAll(archive, nil)
}

func archiveOf(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, header := range headers {
		if err := w.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bytes.Repeat([]byte{'x'}, int(header.Size))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed(t, out.Bytes())
}

func extractTo(t *testing.T, folder string, archive []byte, limits ExtractLimits) (payload.Report, error) {
	t.Helper()
	root, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	return Extract(t.Context(), root, bytes.NewReader(archive), limits)
}

func TestExtract(t *testing.T) {
	modified := time.Date(2026, 8, 14, 12, 3, 0, 0, time.UTC)
	files := fstest.MapFS{
		"tree/empty":            {Mode: fs.ModeDir | 0o700},
		"tree/nested/grüße.txt": {Data: []byte("hello\n"), Mode: 0o4755, ModTime: modified},
		"tree/nothing":          {ModTime: modified},
	}
	source, err := New(files, "tree", Options{RootName: "bundle"})
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if _, err := source.WriteTo(t.Context(), &archive); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	if report, err := extractTo(t, folder, archive.Bytes(), ExtractLimits{}); err != nil || report.WarningCount() != 0 {
		t.Fatalf("report %+v, error %v", report, err)
	}
	if info, err := os.Stat(filepath.Join(folder, "bundle/empty")); err != nil || !info.IsDir() {
		t.Errorf("the empty folder: %v", err)
	}
	for name, want := range map[string]string{"bundle/nested/grüße.txt": "hello\n", "bundle/nothing": ""} {
		got, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v, want %q", name, got, err, want)
			continue
		}
		info, err := os.Stat(filepath.Join(folder, name))
		if err != nil || !info.ModTime().Equal(modified) || info.Mode()&(fs.ModeSetuid|0o111) != 0 {
			t.Errorf("%s has mode %v and time %v, %v", name, info.Mode(), info.ModTime(), err)
		}
	}
}

func TestExtractMembers(t *testing.T) {
	file := func(name string, size int64) tar.Header {
		return tar.Header{Name: name, Typeflag: tar.TypeReg, Size: size}
	}
	link := func(kind byte, name, target string) tar.Header {
		return tar.Header{Name: name, Typeflag: kind, Linkname: target}
	}
	folder := func(name string) tar.Header { return tar.Header{Name: name, Typeflag: tar.TypeDir} }
	limits := ExtractLimits{Bytes: 10000, Entries: 5}
	deep := strings.Repeat("d/", 5)
	valid := archiveOf(t, file("a", 5))
	damaged := bytes.Clone(valid)
	damaged[len(damaged)-1]++ // in the checksum
	anyError := errors.New("any")
	for _, tt := range []struct {
		name     string
		archive  []byte
		err      error
		want     string // the files that are there, in order
		warnings int
	}{
		{"hard link", archiveOf(t, file("a/1", 5), link(tar.TypeLink, "b/2", "a/1")), nil, "a/1 b/2", 0},
		{"links left out", archiveOf(t, link(tar.TypeSymlink, "a", "/etc/passwd"), link(tar.TypeLink, "b", "a"), file("c", 1)), nil, "c", 2},
		{"device left out", archiveOf(t, tar.Header{Name: "a", Typeflag: tar.TypeChar}, tar.Header{Name: "b", Typeflag: tar.TypeFifo}), nil, "", 2},
		{"file behind a symbolic link", archiveOf(t, link(tar.TypeSymlink, "a", ".."), file("a/b", 5)), nil, "a/b", 1},
		{"folder twice", archiveOf(t, folder("a"), folder("a"), file("a/b", 5)), nil, "a/b", 0},
		{"at the limits", archiveOf(t, file(deep+"1", 1), file("2", 1), file("3", 1), file("4", 1), file("5", 1)), nil, "2 3 4 5 " + deep + "1", 0},
		{"no archive", []byte("not an archive"), anyError, "", 0},
		{"cut archive", valid[:len(valid)-6], anyError, "", 0},
		{"wrong checksum", damaged, anyError, "", 0},
		{"above the folder", archiveOf(t, file("../a", 5)), anyError, "", 0},
		{"above it from within", archiveOf(t, file("a/../../a", 5)), anyError, "", 0},
		{"absolute", archiveOf(t, file("/a", 5)), anyError, "", 0},
		{"hard link above the folder", archiveOf(t, link(tar.TypeLink, "a", "../outside")), anyError, "", 0},
		{"long name", archiveOf(t, link(tar.TypeSymlink, strings.Repeat("a", 5000), "b")), anyError, "", 0},
		{"file twice", archiveOf(t, file("a", 5), file("a", 5)), fs.ErrExist, "", 0},
		{"folder over a file", archiveOf(t, file("a", 5), folder("a")), fs.ErrExist, "", 0},
		{"too many bytes", archiveOf(t, file("a", 4000), file("b", 7000)), ErrTooLarge, "", 0},
		{"too many bytes in copies", archiveOf(t, file("a", 4000), link(tar.TypeLink, "b", "a"), link(tar.TypeLink, "c", "a")), ErrTooLarge, "", 0},
		{"too many bytes left out", archiveOf(t, tar.Header{Name: "a", Typeflag: 'Z', Size: 11000}), ErrTooLarge, "", 0},
		{"too many entries", archiveOf(t, folder("a"), folder("a"), folder("a"), folder("a"), folder("a"), folder("a")), ErrTooLarge, "", 0},
		{"too many folders in a name", archiveOf(t, folder("d/"+deep)), ErrTooLarge, "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parent := t.TempDir()
			target := filepath.Join(parent, "target")
			if err := errors.Join(os.Mkdir(target, 0o755), os.WriteFile(filepath.Join(parent, "outside"), nil, 0o600)); err != nil {
				t.Fatal(err)
			}
			report, err := extractTo(t, target, tt.archive, limits)
			if entries, _ := os.ReadDir(parent); len(entries) != 2 {
				t.Errorf("it wrote outside its folder: %v", entries)
			}
			if tt.err != nil {
				if err == nil || tt.err != anyError && !errors.Is(err, tt.err) {
					t.Errorf("error %v, want %v", err, tt.err)
				}
				return
			}
			var got []string
			walkErr := fs.WalkDir(os.DirFS(target), ".", func(name string, entry fs.DirEntry, err error) error {
				if err == nil && !entry.IsDir() {
					got = append(got, name)
				}
				return err
			})
			if err != nil || walkErr != nil || strings.Join(got, " ") != tt.want || report.WarningCount() != tt.warnings {
				t.Errorf("files %q, report %+v, errors %v, %v", got, report, err, walkErr)
			}
		})
	}
}

// GNU tar stores a file with holes as a type of its own, which holds only
// what lies between them.
func TestExtractSparse(t *testing.T) {
	const size = 1 << 20
	content := []byte("starttail")
	header := make([]byte, 512)
	octal := func(at, length, value int) { copy(header[at:], fmt.Sprintf("%0*o", length-1, value)) }
	copy(header, "folder/sparse")
	octal(100, 8, 0o644)
	octal(124, 12, len(content))
	octal(136, 12, 1786708980)
	header[156] = tar.TypeGNUSparse
	copy(header[257:], "ustar  ")
	octal(386, 12, 0)
	octal(398, 12, 5)
	octal(410, 12, size-4)
	octal(422, 12, 4)
	octal(483, 12, size)
	copy(header[148:], "        ")
	sum := 0
	for _, b := range header {
		sum += int(b)
	}
	copy(header[148:], fmt.Sprintf("%06o\x00 ", sum))
	archive := compressed(t, append(append(header, content...), make([]byte, 512-len(content)+1024)...))

	folder := t.TempDir()
	if _, err := extractTo(t, folder, archive, ExtractLimits{Bytes: size}); err != nil {
		t.Fatal(err)
	}
	want := make([]byte, size)
	copy(want, "start")
	copy(want[size-4:], "tail")
	if got, err := os.ReadFile(filepath.Join(folder, "folder/sparse")); err != nil || !bytes.Equal(got, want) {
		t.Errorf("%d bytes, error %v, want the file with its holes filled", len(got), err)
	}
	if _, err := extractTo(t, t.TempDir(), archive, ExtractLimits{Bytes: size - 1}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("above the limit: %v, want ErrTooLarge", err)
	}
}

func TestExtractStops(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	archive := archiveOf(t, tar.Header{Name: "a", Typeflag: tar.TypeReg, Size: 1})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Extract(ctx, root, bytes.NewReader(archive), ExtractLimits{}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	var wide bytes.Buffer
	encoder, err := zstd.NewWriter(&wide, zstd.WithWindowSize(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := encoder.Write(make([]byte, 4<<20)); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(t.Context(), root, &wide, ExtractLimits{Window: 1 << 19}); !errors.Is(err, zstd.ErrWindowSizeExceeded) {
		t.Errorf("a window above the limit: %v", err)
	}
}
