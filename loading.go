package gofiledialog

import (
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// loadingOverlayDelay is how long a background folder load may take before
// the "Loading…" overlay appears. Most local folders list faster than this,
// so the overlay never flashes for them.
const loadingOverlayDelay = 150 * time.Millisecond

// loadingOverlay covers the file views while a folder is being read in the
// background, showing which folder is loading, an indeterminate progress
// bar, and a Cancel button. It absorbs taps so the stale listing underneath
// can't be clicked.
type loadingOverlay struct {
	root     *tappableContainer
	label    *widget.Label
	progress *widget.ProgressBarInfinite
	cancel   *widget.Button
}

func newLoadingOverlay(onCancel func()) *loadingOverlay {
	o := &loadingOverlay{
		label:    widget.NewLabel(""),
		progress: widget.NewProgressBarInfinite(),
		cancel:   widget.NewButton("Cancel", onCancel),
	}
	o.label.Alignment = fyne.TextAlignCenter
	o.label.Truncation = fyne.TextTruncateEllipsis
	o.progress.Stop()

	shade := canvas.NewRectangle(shadeColor())
	cardBG := canvas.NewRectangle(theme.Color(theme.ColorNameOverlayBackground))
	cardBG.CornerRadius = theme.InputRadiusSize()
	card := container.NewStack(cardBG, container.NewPadded(container.NewVBox(
		o.label, o.progress, container.NewCenter(o.cancel),
	)))
	sized := container.New(fixedWidthLayout{width: 360}, card)
	o.root = newTappableContainer(container.NewStack(shade, container.NewCenter(sized)), nil)
	o.root.Hide()
	return o
}

func shadeColor() color.Color {
	r, g, b, _ := theme.Color(theme.ColorNameBackground).RGBA()
	return color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 0xb0}
}

func (o *loadingOverlay) show(dir string) {
	o.label.SetText("Loading " + dir + "…")
	o.progress.Start()
	o.root.Show()
}

func (o *loadingOverlay) hide() {
	o.progress.Stop()
	o.root.Hide()
}

func (o *loadingOverlay) visible() bool { return o.root.Visible() }
