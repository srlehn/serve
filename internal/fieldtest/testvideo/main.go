// Testvideo makes a video of the codes of a run, for a screen that no serve can
// reach, such as a TV that plays from a USB stick. It needs ffmpeg.
//
//	go run ./internal/fieldtest/testvideo SCRIPT.json OUTPUT.mp4
package main

import (
	"context"
	"flag"
	"fmt"
	"image"
	"os"
	"os/signal"

	"github.com/srlehn/serve/internal/fieldtest"
)

func main() {
	options := fieldtest.VideoOptions{}
	flag.StringVar(&options.Codec, `codec`, `h264`, "h264 or h265")
	flag.Float64Var(&options.Limit, `mbit`, 28, "most Mbit/s that the player takes")
	flag.IntVar(&options.Size.X, `width`, 1920, "pixels of the picture")
	flag.IntVar(&options.Size.Y, `height`, 1080, "pixels of the picture")
	flag.BoolVar(&options.Plain, `plain`, false, "for a receiver outside of a run, which passes over the codes of tests")
	flag.Parse()
	if flag.NArg() != 2 {
		fmt.Fprintln(os.Stderr, `usage: testvideo [flags] SCRIPT.json OUTPUT.mp4`)
		os.Exit(2)
	}
	if err := run(flag.Arg(0), flag.Arg(1), options); err != nil {
		fmt.Fprintln(os.Stderr, `testvideo:`, err)
		os.Exit(1)
	}
}

func run(script, target string, options fieldtest.VideoOptions) error {
	if options.Size.X%2 != 0 || options.Size.Y%2 != 0 || !options.Size.In(image.Rect(320, 240, 7681, 4321)) {
		return fmt.Errorf(`no video has %v pixels`, options.Size)
	}
	data, err := os.ReadFile(script)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return fieldtest.WriteVideo(ctx, data, target, options, func(format string, args ...any) {
		fmt.Printf(format+"\n", args...)
	})
}
