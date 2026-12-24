package unixarchive

import (
	"archive/tar"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/srlehn/serve/internal/payload"
)

const (
	defaultExtractBytes   = 1 << 30
	defaultExtractEntries = 1 << 16
	// The zstd command asks for this window at its highest level.
	defaultExtractWindow = 128 << 20
	// maxNameLen is the longest path that common systems take.
	maxNameLen = 4096
)

// ErrTooLarge is the error of Extract for an archive beyond its limits.
var ErrTooLarge = errors.New(`unixarchive: the archive is too large`)

// ExtractLimits bounds what an archive may unpack to, since a small one can
// hold far more than the receiver has room for. A field that is zero or
// negative selects its default.
type ExtractLimits struct {
	// Bytes bounds the size of all files, and apart from that the
	// decompressed archive; default 1 GiB. Holes in a file count.
	Bytes int64
	// Entries bounds the members of the archive, and apart from that the
	// folders made, of which one long name can ask for many; default 65536.
	Entries int
	// Window bounds the memory of the decompressor; default 128 MiB.
	Window uint64
}

// Extract unpacks an archive of a Source, or another tar archive compressed
// with zstd, into dst, which should be an empty folder. The archive may come
// from a stranger:
//
//   - A member outside dst or one that exists already is an error.
//   - A symbolic link, a device or a hard link to one is left out, with a
//     warning in the report.
//   - Any other hard link becomes a copy.
//   - Files keep their modification time. Owners, permissions and other
//     metadata are not taken over.
//
// After an error dst holds a part of the archive, which is for the caller
// to delete.
func Extract(ctx context.Context, dst *os.Root, archive io.Reader, limits ExtractLimits) (payload.Report, error) {
	x := extractor{
		ctx:      ctx,
		dst:      dst,
		bytes:    cmp.Or(max(limits.Bytes, 0), defaultExtractBytes),
		entries:  cmp.Or(max(limits.Entries, 0), defaultExtractEntries),
		warnings: newWarnings(payload.Report{}, nil, nil),
	}
	decoder, err := zstd.NewReader(contextReader{ctx, archive}, zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxWindow(cmp.Or(limits.Window, defaultExtractWindow)))
	if err != nil {
		return x.warnings.report, err
	}
	defer decoder.Close()
	err = x.extract(&cappedReader{decoder, x.bytes})
	return x.warnings.report, err
}

type extractor struct {
	ctx      context.Context
	dst      *os.Root
	bytes    int64 // left for files
	entries  int
	folders  int
	warnings *warningSet
}

func (x *extractor) extract(archive io.Reader) error {
	members := tar.NewReader(archive)
	for count := 0; ; count++ {
		header, err := members.Next()
		if err == io.EOF {
			// the checksum of the zstd frame comes after the last member
			_, err := io.Copy(io.Discard, archive)
			return err
		}
		if err != nil {
			return err
		}
		if count == x.entries {
			return ErrTooLarge
		}
		if err := x.member(header, members); err != nil {
			return err
		}
	}
}

func (x *extractor) member(header *tar.Header, content io.Reader) error {
	name, err := localName(header.Name)
	if err != nil {
		return err
	}
	switch header.Typeflag {
	case tar.TypeDir:
		return x.folder(name)
	case tar.TypeReg, tar.TypeGNUSparse:
		return x.file(name, content, header.Size, header.ModTime)
	case tar.TypeLink:
		target, err := localName(header.Linkname)
		if err != nil {
			return err
		}
		info, err := x.dst.Lstat(target)
		if err != nil || !info.Mode().IsRegular() {
			x.warnings.add(name, `hard link left out, as its target is no file`)
			return nil
		}
		original, err := x.dst.Open(target)
		if err != nil {
			return err
		}
		defer original.Close()
		return x.file(name, original, info.Size(), header.ModTime)
	case tar.TypeSymlink:
		x.warnings.add(name, `symbolic link left out`)
	default:
		x.warnings.add(name, `special file left out`)
	}
	return nil
}

func (x *extractor) file(name string, content io.Reader, size int64, modified time.Time) error {
	if x.bytes -= size; x.bytes < 0 {
		return ErrTooLarge
	}
	if err := x.folder(path.Dir(name)); err != nil {
		return err
	}
	file, err := x.dst.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, contextReader{x.ctx, content})
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := x.dst.Chtimes(name, modified, modified); err != nil {
		x.warnings.add(name, fmt.Sprintf("modification time not set: %v", err))
	}
	return nil
}

// folder makes a folder with its parents. os.Root.MkdirAll does not tell how
// many it has made.
func (x *extractor) folder(name string) error {
	if name == `.` {
		return nil
	}
	err := x.dst.Mkdir(name, 0o755)
	if errors.Is(err, fs.ErrNotExist) {
		if err := x.folder(path.Dir(name)); err != nil {
			return err
		}
		err = x.dst.Mkdir(name, 0o755)
	}
	if errors.Is(err, fs.ErrExist) {
		if info, statErr := x.dst.Lstat(name); statErr == nil && info.IsDir() {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if x.folders++; x.folders > x.entries {
		return ErrTooLarge
	}
	return nil
}

func localName(name string) (string, error) {
	clean := path.Clean(name)
	if len(clean) > maxNameLen {
		return ``, fmt.Errorf("unixarchive: a name of %d bytes is too long", len(clean))
	}
	if !filepath.IsLocal(filepath.FromSlash(clean)) {
		return ``, fmt.Errorf("unixarchive: %q is outside the folder", clean)
	}
	return clean, nil
}

// cappedReader fails once more than left bytes were read, where
// io.LimitReader would end the archive early without an error.
type cappedReader struct {
	io.Reader
	left int64
}

func (r *cappedReader) Read(data []byte) (int, error) {
	n, err := r.Reader.Read(data)
	if r.left -= int64(n); r.left < 0 {
		return 0, ErrTooLarge
	}
	return n, err
}
