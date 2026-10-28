// Command dtnctl is the command-line client for a local dtnd.
//
// Phase 0 skeleton: only "version" works. "send", "inbox", "peers" and
// "store" talk to dtnd's local API, which arrives in Phase 1.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/rumetla/dtnd/internal/version"
)

const usage = `usage: dtnctl <command>

commands:
  version   print the version
  send      send a message            (Phase 1)
  inbox     list received messages    (Phase 1)
  peers     list current neighbours   (Phase 2)
  store     show bundle store stats   (Phase 1)
`

var errUsage = errors.New("usage")

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, errUsage) {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "dtnctl:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "version", "-version", "--version":
		_, err := fmt.Fprintln(stdout, version.String("dtnctl"))
		return err
	case "send", "inbox", "peers", "store":
		return fmt.Errorf("%q is not implemented yet (see the usage for its phase)", args[0])
	case "help", "-h", "--help":
		_, err := fmt.Fprint(stdout, usage)
		return err
	default:
		return errUsage
	}
}
