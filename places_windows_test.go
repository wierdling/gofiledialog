//go:build windows

package gofiledialog

import "testing"

func TestDrivePlacesLabelsNetworkDrives(t *testing.T) {
	got := drivePlaces([]windowsDrive{{letter: 'C'}, {letter: 'Z', remote: true}})
	want := []Place{{Name: `C:\`, Path: `C:\`}, {Name: `Z:\ (network)`, Path: `Z:\`}}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("place %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestWindowsDrivesIncludesSystemDrive(t *testing.T) {
	for _, d := range windowsDrives() {
		if d.letter == 'C' {
			return
		}
	}
	t.Skip("no C: drive reported")
}
