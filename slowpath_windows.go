//go:build windows

package gofiledialog

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// isSlowPath reports whether path lives on a network location, where a
// single stat or directory read can block for ~20 seconds when the server is
// unreachable. Such paths must never be touched on the UI goroutine. The
// check itself only asks Windows about the drive type and does not contact
// the server.
func isSlowPath(path string) bool {
	if strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, `//`) {
		return true
	}
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || vol[1] != ':' {
		return false
	}
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return false
	}
	return windows.GetDriveType(root) == windows.DRIVE_REMOTE
}
