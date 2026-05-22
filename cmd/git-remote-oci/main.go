package main

import (
	"fmt"
	"os"

	"github.com/git-remote-oci/git-remote-oci/internal/remote"
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "squash" {
		if err := remote.SquashCLI(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "[git-remote-oci] %v\n", err)
			os.Exit(1)
		}
		return
	}
	if err := remote.Main(); err != nil {
		fmt.Fprintf(os.Stderr, "[git-remote-oci] %v\n", err)
		os.Exit(1)
	}
}
