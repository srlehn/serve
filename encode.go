package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/srlehn/jabcode/jabenc"
	"github.com/srlehn/jabcode/jabenc/gpu"
	"github.com/srlehn/serve/internal/payload"
	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
	"github.com/srlehn/serve/jabstream/receive"
	"github.com/srlehn/serve/unixarchive"
)

// newGPUEncoder has the codes of a stream encoded on the GPU, if the computer
// has a real one.
func newGPUEncoder(plan *jabenc.OpaquePlan) (jabstream.Encoder, error) {
	return gpu.NewEncoder(plan)
}

// maxExportModulePx bounds the memory and the size of an export, which
// grow with the square of the module size.
const maxExportModulePx = 16

func runEncode(args []string, output io.Writer) error {
	flags := commandFlags("encode", " FILE_OR_FOLDER", output)
	dst := flags.StringP("output", "o", "", "output `FILE`: .gif, .apng, or .mkv (default INPUT.jab.gif)")
	settings := []struct{ name, short, help string }{
		{"colors", "c", "JAB palette size `N` (default 8)"},
		{"ecc", "e", "error correction `LEVEL` from 1 to 10 (default depends on colors)"},
		{"fps", "r", "symbols per second `RATE` from 0.1 to 60 (default 5)"},
		{"version", "", "square symbol version `N` from 1 to 32 (default 20)"},
		{"area", "", "`WxH` in modules, e.g. 239x135 (replaces version)"},
		{"single", "", "fill the area with docked symbols or with one symbol: `0|1` (default 0)"},
		{"quiet", "", "leave out or include the quiet zone: `0|1` (default 0)"},
		{"module", "", "`PIXELS` per module from 1 to 16 (default 8)"},
	}
	for _, setting := range settings {
		flags.StringP(setting.name, setting.short, "", setting.help)
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("expected one file or folder (see serve encode -h)")
	}
	query := make(url.Values)
	for _, setting := range settings {
		query.Set(setting.name, flags.Lookup(setting.name).Value.String())
	}
	options, err := webui.JABOptions(query, maxExportModulePx)
	if err != nil {
		return err
	}
	// Each sequential part appears once in an export, so one full pass
	// covers the message without relying on the fountain solver.
	options.Fountain = false
	options.NewEncoder = newGPUEncoder
	input, err := filepath.Abs(flags.Arg(0))
	if err != nil {
		return err
	}
	if *dst == "" {
		*dst = input + ".jab.gif"
	}
	target, err := filepath.Abs(*dst)
	if err != nil {
		return err
	}
	format := strings.ToLower(filepath.Ext(target))
	switch format {
	case ".gif", ".apng", ".mkv":
	default:
		return errors.New("output extension must be .gif, .apng, or .mkv")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	name, data, err := exportPayload(ctx, input, output)
	if err != nil {
		return err
	}
	stream, err := jabstream.Encode(name, data, options)
	if err != nil {
		return err
	}
	if err := verifyExport(ctx, stream, name, data); err != nil {
		return fmt.Errorf("verify JAB stream: %w", err)
	}
	if err := writeExport(ctx, stream, target, format, output); err != nil {
		return err
	}
	fmt.Fprintf(output, "wrote %s (%d JAB symbols at %g symbols/s)\n", target, stream.NumFrames(), stream.FPS())
	return nil
}

func exportPayload(ctx context.Context, input string, output io.Writer) (string, []byte, error) {
	info, err := os.Stat(input)
	if err != nil {
		return "", nil, err
	}
	var source payload.Source
	switch {
	case info.IsDir():
		root, err := os.OpenRoot(input)
		if err != nil {
			return "", nil, err
		}
		defer root.Close()
		base := filepath.Base(input)
		if filepath.Dir(input) == input {
			base = "archive"
		}
		source, err = unixarchive.New(root.FS(), ".", unixarchive.Options{
			RootName: base, OSRoot: root, Small: true,
			Warning: func(warning payload.Warning) {
				fmt.Fprintf(output, "%s: %s\n", warning.Path, warning.Message)
			},
		})
		if err != nil {
			return "", nil, err
		}
	case info.Mode().IsRegular():
		source, err = payload.OpenFile(os.DirFS(filepath.Dir(input)), filepath.Base(input))
		if err != nil {
			return "", nil, err
		}
	default:
		return "", nil, errors.New("input must be a regular file or a directory")
	}
	data, report, err := payload.ReadAll(ctx, source, maxBarcodeFileSize)
	if err != nil {
		return "", nil, err
	}
	if report.WarningCount() != 0 {
		return "", nil, errors.New("could not archive the complete folder")
	}
	return source.Filename(), data, nil
}

func verifyExport(ctx context.Context, stream *jabstream.Stream, name string, data []byte) error {
	collector := receive.NewCollector(receive.Limits{})
	for frame := range stream.FrameBytes() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := collector.AddBytes(frame); err != nil {
			return err
		}
	}
	gotName, gotData, err := collector.FileByID(stream.FileID())
	if err != nil {
		return err
	}
	if gotName != name || !bytes.Equal(gotData, data) {
		return errors.New("reassembled payload differs from the input")
	}
	return nil
}

func writeExport(ctx context.Context, stream *jabstream.Stream, target, format string, output io.Writer) (err error) {
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(target))
		}
	}()
	if format == ".gif" {
		return errors.Join(stream.WriteGIF(ctx, file, jabstream.PictureOptions{}), file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return writeJABMedia(ctx, target, format, stream, output)
}

func writeJABMedia(ctx context.Context, target, format string, stream *jabstream.Stream, output io.Writer) error {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return errors.New("APNG and MKV exports require ffmpeg on PATH")
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "image2pipe", "-framerate", strconv.FormatFloat(stream.FPS(), 'f', -1, 64),
		"-c:v", "png", "-i", "pipe:0"}
	if format == ".apng" {
		args = append(args, "-c:v", "apng", "-pix_fmt", "rgb24", "-plays", "0", "-f", "apng")
	} else {
		args = append(args, "-c:v", "ffv1", "-pix_fmt", "bgr0", "-f", "matroska")
	}
	cmd := exec.CommandContext(ctx, ffmpeg, append(args, target)...)
	cmd.Stderr = output
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return err
	}
	var frameErr error
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	for frame, err := range stream.Frames() {
		if err != nil {
			frameErr = err
			break
		}
		if frameErr = encoder.Encode(stdin, frame); frameErr != nil {
			break
		}
	}
	closeErr := stdin.Close()
	if err := cmd.Wait(); err != nil {
		frameErr = errors.Join(frameErr, fmt.Errorf("ffmpeg: %w", err))
	}
	return errors.Join(frameErr, closeErr, ctx.Err())
}
