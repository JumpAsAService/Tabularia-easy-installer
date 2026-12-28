// tabularia-installer installs Tabularia on this computer, in a kind cluster of its own.
package main

import (
	"os"

	"github.com/JumpAsAService/Tabularia-easy-installer/cli"
)

func main() { os.Exit(cli.Main(os.Args[1:])) }
