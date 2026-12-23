//go:build !linux

package install

// elsewhere Docker lives in a virtual machine: what counts is what it was given.
func availableMemory() (int64, bool) { return 0, false }
