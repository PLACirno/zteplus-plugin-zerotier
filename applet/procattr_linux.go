//go:build linux

package applet

import "syscall"

// childProcAttr asks the kernel to SIGTERM zerotier-one if the controller dies.
func childProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
