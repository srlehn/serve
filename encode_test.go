package main

import (
	"bytes"
	"context"
	"image"
	"image/gif"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/srlehn/jabcode"
	"github.com/srlehn/serve/jabstream"
	"github.com/srlehn/serve/jabstream/receive"
)

func TestEncodeCommand(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "sample.bin")
	data := exportTestData()
	if err := os.WriteFile(input, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	colors := slices.Max(jabstream.SupportedColors())
	if code := runCLI([]string{"encode", "-c", strconv.Itoa(colors), "--version", "8", "--module=6", input}, &output); code != 0 {
		t.Fatalf("exit %d: %s", code, &output)
	}
	target := input + ".jab.gif"
	first, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	animation, err := gif.DecodeAll(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := jabstream.Encode("sample.bin", data, &jabstream.Options{
		Plan: jabstream.Plan{Colors: colors, Version: 8}, ModulePx: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(animation.Image) != stream.NumFrames() || len(animation.Image) < 2 || animation.LoopCount != 0 {
		t.Fatalf("GIF has %d frames and loop count %d", len(animation.Image), animation.LoopCount)
	}
	decoder := jabcode.NewStream()
	collector := receive.NewCollector(receive.Limits{})
	var i int
	for frame, err := range stream.Frames() {
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(frameRGB(frame), frameRGB(animation.Image[i])) || animation.Delay[i] != 20 {
			t.Fatalf("GIF frame %d changed pixels or playback delay", i)
		}
		message, err := decoder.DecodeMessage(animation.Image[i])
		if err != nil {
			t.Fatalf("decode GIF frame %d: %v", i, err)
		}
		if _, err := collector.AddBytes(message.Data); err != nil {
			t.Fatal(err)
		}
		i++
	}
	name, decoded, err := collector.FileByID(stream.FileID())
	if err != nil || name != "sample.bin" || !bytes.Equal(decoded, data) {
		t.Fatalf("GIF payload differs from the original: %q, %v", name, err)
	}
	if code := runCLI([]string{"encode", input}, &output); code == 0 {
		t.Fatal("encode overwrote an existing export")
	}
	after, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(after, first) {
		t.Fatalf("existing export changed: %v", err)
	}
}

func TestJABMediaExactPixels(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	stream, err := jabstream.Encode("sample.bin", exportTestData(), &jabstream.Options{
		Plan:     jabstream.Plan{Colors: slices.Max(jabstream.SupportedColors()), Version: 8},
		ModulePx: 1, FPS: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	var want []byte
	for frame, err := range stream.Frames() {
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, frameRGB(frame)...)
	}
	for _, extension := range []string{".apng", ".mkv"} {
		t.Run(extension, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "sample"+extension)
			var stderr bytes.Buffer
			if err := writeExport(t.Context(), stream, target, extension, &stderr); err != nil {
				t.Fatalf("%v: %s", err, &stderr)
			}
			cmd := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-i", target,
				"-f", "rawvideo", "-c:v", "rawvideo", "-threads", "1", "-pix_fmt", "rgb24", "pipe:1")
			cmd.Stderr = &stderr
			got, err := cmd.Output()
			if err != nil {
				t.Fatalf("%v: %s", err, &stderr)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("decoded pixels differ (got %d bytes, want %d)", len(got), len(want))
			}
		})
	}
}

func TestEncodeFolder(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "photos")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "sample.bin"), exportTestData(), 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	name, data, err := exportPayload(context.Background(), folder, &output)
	if err != nil || name != "photos.tar.zst" || len(data) == 0 {
		t.Fatalf("folder payload %q (%d bytes): %v %s", name, len(data), err, &output)
	}
	if code := runCLI([]string{"encode", folder, "--module", "17"}, &output); code == 0 {
		t.Fatal("encode accepted modules larger than it allows")
	}
	if code := runCLI([]string{"encode", folder, "--module", "1"}, &output); code != 0 {
		t.Fatalf("exit %d: %s", code, &output)
	}
}

func exportTestData() []byte {
	random := rand.NewChaCha8([32]byte{1})
	data := make([]byte, 4096)
	random.Read(data)
	return data
}

func frameRGB(frame image.Image) []byte {
	bounds := frame.Bounds()
	pixels := make([]byte, 0, bounds.Dx()*bounds.Dy()*3)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := frame.At(x, y).RGBA()
			pixels = append(pixels, byte(r>>8), byte(g>>8), byte(b>>8))
		}
	}
	return pixels
}
