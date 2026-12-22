//go:build linux && !android

package main

import (
	"log"
	"os"

	"golang.org/x/sys/unix"
)

var setPtracer = func() error {
	return unix.Prctl(unix.PR_SET_PTRACER, unix.PR_SET_PTRACER_ANY, 0, 0, 0)
}

// allowMdevGDB mirrors allow_mdev_gdb() in Buksa/movian
// (src/arch/linux/linux_misc.c): only the exact value "1" opts in.
func allowMdevGDB() {
	if os.Getenv("MOVIAN_MDEV_ALLOW_GDB") != "1" {
		return
	}
	if err := setPtracer(); err != nil {
		log.Printf("Unable to enable mdev GDB capture: %v", err)
	}
}
