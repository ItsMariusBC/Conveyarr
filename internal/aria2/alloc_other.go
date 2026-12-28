//go:build !linux

package aria2

// Allocation picks aria2's file-allocation method.
func Allocation(string) string { return "none" }
