//go:build windows

package remote

func setUmask(mask int) int { return 0 }
