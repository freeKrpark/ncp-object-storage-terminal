//go:build !windows

package client

// enableANSI is a no-op: Unix terminals already understand escape sequences.
func enableANSI() {}
