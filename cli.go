package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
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
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(output, "serve %s: %v\n", args[0], err)
		return 1
	}
	return 0
}

func commandFlags(name, operands string, output io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet("serve "+name, flag.ContinueOnError)
	flags.SetOutput(output)
	flags.Usage = func() {
		fmt.Fprintln(output, "Usage:", flags.Name(), "[flags]"+operands)
		flags.PrintDefaults()
	}
	return flags
}
