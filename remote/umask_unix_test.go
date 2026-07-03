//go:build !windows

package remote

import "syscall"

func setUmask(mask int) int { return syscall.Umask(mask) }
