package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/pflag"
)

func runCLI(args []string, output io.Writer) int {
	usage := func() {
		fmt.Fprintln(output, "Usage: serve webui [flags]")
		fmt.Fprintln(output, "       serve encode [flags] FILE_OR_FOLDER")
	}
	if len(args) == 0 {
		usage()
		return 2
	}
	var err error
	switch args[0] {
	case "webui":
		err = runWebUI(args[1:], output)
	case "encode":
		err = runEncode(args[1:], output)
	case "help", "-h", "--help":
		usage()
		return 0
	default:
		fmt.Fprintf(output, "serve: unknown command %q\n", args[0])
		usage()
		return 2
	}
	if errors.Is(err, pflag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(output, "serve %s: %v\n", args[0], err)
		return 1
	}
	return 0
}

func commandFlags(name, operands string, output io.Writer) *pflag.FlagSet {
	flags := pflag.NewFlagSet("serve "+name, pflag.ContinueOnError)
	flags.SetOutput(output)
	flags.SortFlags = false
	flags.Usage = func() {
		fmt.Fprintln(output, "Usage:", flags.Name(), "[flags]"+operands)
		flags.PrintDefaults()
	}
	return flags
}
