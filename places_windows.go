//go:build windows

package gofiledialog

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// listPlaces returns the sidebar shortcuts on Windows: the user's known
// folders followed by every mounted drive letter.
//
// Drives are enumerated with GetLogicalDrives/GetDriveType rather than by
// stat'ing each letter: a stat of a mapped network drive whose server is
// unreachable blocks for ~20 seconds (the SMB timeout), and this runs on the
// UI goroutine while the dialog is being built, so a single disconnected
// mapping used to freeze every dialog open.
func listPlaces() []Place {
	var places []Place
	if home, err := os.UserHomeDir(); err == nil && existingDir(home) {
		places = append(places, homePlaces(home)...)
	}
	return append(places, drivePlaces(windowsDrives())...)
}

// windowsDrive is one drive letter reported by the OS.
type windowsDrive struct {
	letter rune
	remote bool
}

// windowsDrives lists drive letters without touching the drives themselves.
// Optical/removable drives with no media are kept (like Explorer); remote
// drives are flagged so they can be labelled.
func windowsDrives() []windowsDrive {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var drives []windowsDrive
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := 'A' + rune(i)
		root, err := windows.UTF16PtrFromString(fmt.Sprintf("%c:\\", letter))
		if err != nil {
			continue
		}
		switch windows.GetDriveType(root) {
		case windows.DRIVE_UNKNOWN, windows.DRIVE_NO_ROOT_DIR:
			continue
		case windows.DRIVE_REMOTE:
			drives = append(drives, windowsDrive{letter: letter, remote: true})
		default:
			drives = append(drives, windowsDrive{letter: letter})
		}
	}
	return drives
}

func drivePlaces(drives []windowsDrive) []Place {
	places := make([]Place, 0, len(drives))
	for _, d := range drives {
		root := fmt.Sprintf("%c:\\", d.letter)
		name := root
		if d.remote {
			name += " (network)"
		}
		places = append(places, Place{Name: name, Path: root})
	}
	return places
}
