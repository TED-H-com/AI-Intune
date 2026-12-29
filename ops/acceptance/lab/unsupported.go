//go:build !linux

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "Run the lab in the Debian guest.")
	os.Exit(2)
}
