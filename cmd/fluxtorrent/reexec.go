
package main

import (
	"os"
	"syscall"
)

// reExec replaces the process in place (same PID), which is what keeps a
// Docker container (binary as PID 1) running across a restart.
func reExec() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}
