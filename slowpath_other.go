//go:build !windows

package gofiledialog

// isSlowPath reports whether path is known to be on a network location. Only
// Windows drive types are detected for now.
func isSlowPath(string) bool { return false }
