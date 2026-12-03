// Command rish runs RV64 Linux programs in a software-emulated
// RISC-V sandbox.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "rish: no guest program yet")
	os.Exit(1)
}
