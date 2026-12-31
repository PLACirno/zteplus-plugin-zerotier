//go:build !linux

package applet

import "syscall"

func childProcAttr() *syscall.SysProcAttr { return nil }
