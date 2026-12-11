package gofiledialog

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

const doubleClickThreshold = 400 * time.Millisecond

// entryView is the subset of widget.Table/widget.List/widget.GridWrap that
// Browser needs to reset/refresh uniformly regardless of which view is
// currently active.
type entryView interface {
	fyne.CanvasObject
	UnselectAll()
	ScrollToTop()
}

// Browser is the core directory-browsing widget shared by the Open, Save and
// Folder dialogs. It supports Details, List, and Small/Medium/Large icon
// views over the same underlying entries.
type Browser struct {
	dir        string
	entries    []FileEntry
	showHidden bool
	filter     func(FileEntry) bool
	multi      bool

	table *widget.Table
	list  *widget.List
	grids map[ViewMode]*widget.GridWrap
	views []entryView

	viewMode  ViewMode
	stack     *fyne.Container // viewStack plus the loading overlay
	viewStack *fyne.Container // the five views; exactly one is visible
	thumbs    *thumbnailer
	closeOnce sync.Once
	closed    bool

	// asyncLoad makes navigation read folders on a background goroutine,
	// with a "Loading…" overlay, instead of blocking the UI. Dialogs enable
	// it; a Browser from NewBrowser stays synchronous so its navigation
	// methods report errors directly.
	asyncLoad bool
	// loadSeq identifies the newest folder load. Any newer navigation, a
	// Cancel, or a direct applyListing bumps it, so a slow load that
	// finishes later is discarded instead of replacing what's on screen.
	loadSeq uint64
	overlay *loadingOverlay

	columns []Column
	sortCol ColumnID
	sortAsc bool

	history   []string
	histIndex int

	selectedRow int
	// selectedRows tracks explicit file selections by stable path rather than
	// display index, so sorting and switching views do not change membership.
	selectedRows  map[string]bool
	selectingRow  bool
	lastClickRow  int
	lastClickTime time.Time

	// OnActivate fires when the user activates a file row. Directories are
	// navigated into as soon as they are selected because Fyne's collection
	// widgets do not emit a second OnSelected event for the already-selected
	// item.
	OnActivate func(entry FileEntry)

	// OnDirChanged fires whenever the browser finishes navigating to a new
	// directory, so a toolbar/breadcrumb can refresh its state.
	OnDirChanged func(dir string)

	// OnSelectionChanged fires when the selected entry set changes.
	OnSelectionChanged func()

	// OnError fires when a navigation attempt (double-click, Back/Forward/Up,
	// or a path typed into a breadcrumb) fails, e.g. permission denied.
	OnError func(err error)

	// OnSettingsChanged fires whenever persisted dialog state (sort, column
	// visibility/width, show-hidden) changes, so a caller can save it.
	OnSettingsChanged func()
}

// NewBrowser creates a Browser listing startDir.
func NewBrowser(startDir string) (*Browser, error) {
	return newBrowser(startDir, nil, nil, false)
}

// newBrowser creates a Browser with optional persisted settings and file
// filter already applied, so startDir is listed exactly once. (Listing,
// sorting and refreshing every view is the dominant cost of opening a large
// folder, so building first and re-listing for settings and filter tripled
// it.)
//
// With async set, later navigation loads folders in the background (see
// asyncLoad). The first listing is also done in the background when
// startDir is on a network location, falling back to the home folder if it
// can't be read; a local startDir is listed immediately so the dialog opens
// populated.
func newBrowser(startDir string, settings *Settings, filter func(FileEntry) bool, async bool) (*Browser, error) {
	b := &Browser{
		selectedRow:  -1,
		selectedRows: make(map[string]bool),
		lastClickRow: -1,
		histIndex:    -1,
		columns:      defaultColumns(),
		sortCol:      ColName,
		sortAsc:      true,
		viewMode:     ViewDetails,
		thumbs:       newThumbnailer(),
	}
	b.table = newDetailsTable(b)
	b.list = newEntryList(b)
	b.grids = map[ViewMode]*widget.GridWrap{
		ViewSmallIcons:  newIconGrid(b, smallIconSize),
		ViewMediumIcons: newIconGrid(b, mediumIconSize),
		ViewLargeIcons:  newIconGrid(b, largeIconSize),
	}
	b.views = []entryView{b.table, b.list, b.grids[ViewSmallIcons], b.grids[ViewMediumIcons], b.grids[ViewLargeIcons]}

	b.viewStack = container.NewStack(b.table, b.list,
		b.grids[ViewSmallIcons], b.grids[ViewMediumIcons], b.grids[ViewLargeIcons])
	b.overlay = newLoadingOverlay(b.CancelLoading)
	b.stack = container.NewStack(b.viewStack, b.overlay.root)
	if settings != nil {
		b.loadSettings(*settings)
	}
	b.filter = filter
	b.showActiveView()

	startDir = filepath.Clean(startDir)
	if async && isSlowPath(startDir) {
		b.asyncLoad = true
		b.dir = startDir
		b.loadDir(startDir, func(entries []FileEntry) {
			b.pushHistory(startDir)
			b.applyListing(startDir, entries)
		}, func(err error) {
			b.reportError(err)
			if home := defaultStartDir(); filepath.Clean(home) != startDir {
				_ = b.NavigateTo(home)
			}
		})
		return b, nil
	}
	if err := b.NavigateTo(startDir); err != nil {
		return nil, err
	}
	b.asyncLoad = async
	return b, nil
}

// loadDir lists dir and passes the entries to commit. Synchronously, a
// listing error is returned. With asyncLoad, it returns nil at once: the
// listing runs on a background goroutine (an unreachable network folder can
// take ~20 seconds to fail), the loading overlay appears if it takes longer
// than loadingOverlayDelay, and commit or onErr (default: OnError) runs on
// the UI goroutine afterwards unless a newer load or Cancel superseded it.
func (b *Browser) loadDir(dir string, commit func([]FileEntry), onErr func(error)) error {
	if !b.asyncLoad {
		entries, err := listDir(dir, b.showHidden, b.filter)
		if err != nil {
			return err
		}
		commit(entries)
		return nil
	}
	if onErr == nil {
		onErr = b.reportError
	}
	b.loadSeq++
	seq := b.loadSeq
	showHidden, filter := b.showHidden, b.filter
	time.AfterFunc(loadingOverlayDelay, func() {
		fyne.Do(func() {
			if seq == b.loadSeq && !b.closed {
				b.overlay.show(dir)
				// The overlay has never been drawn while hidden, so the
				// window doesn't know about it yet; repaint via its parent.
				if c := fyne.CurrentApp().Driver().CanvasForObject(b.stack); c != nil {
					c.Refresh(b.stack)
				}
			}
		})
	})
	go func() {
		entries, err := backgroundListDir(dir, showHidden, filter)
		fyne.Do(func() {
			if seq != b.loadSeq || b.closed {
				return
			}
			b.loadSeq++ // stop the pending overlay timer from showing it
			b.overlay.hide()
			if err != nil {
				onErr(err)
				return
			}
			commit(entries)
		})
	}()
	return nil
}

// backgroundListDir is the listing used by background loads; tests replace
// it to simulate slow or failing folders.
var backgroundListDir = func(dir string, showHidden bool, filter func(FileEntry) bool) ([]FileEntry, error) {
	return listDir(dir, showHidden, filter)
}

// Loading reports whether a background folder load is in progress.
func (b *Browser) Loading() bool {
	return b.overlay != nil && b.overlay.visible()
}

// CancelLoading abandons the folder load in progress, if any, and keeps the
// current listing. The underlying read can't be interrupted, so it finishes
// on its own and its result is discarded.
func (b *Browser) CancelLoading() {
	b.loadSeq++
	if b.overlay != nil {
		b.overlay.hide()
	}
}

func (b *Browser) reportError(err error) {
	if b.OnError != nil {
		b.OnError(err)
	}
}

func (b *Browser) pushHistory(dir string) {
	if b.histIndex >= 0 {
		b.history = b.history[:b.histIndex+1]
	}
	b.history = append(b.history, dir)
	b.histIndex = len(b.history) - 1
}

// VisibleColumns returns the currently visible columns in display order.
func (b *Browser) VisibleColumns() []Column {
	visible := make([]Column, 0, len(b.columns))
	for _, col := range b.columns {
		if col.Visible {
			visible = append(visible, col)
		}
	}
	return visible
}

// Columns returns every registered column (visible or not), for building a
// "choose columns" menu.
func (b *Browser) Columns() []Column {
	return append([]Column(nil), b.columns...)
}

// SetColumnVisible shows or hides a column. Name cannot be hidden.
func (b *Browser) SetColumnVisible(id ColumnID, visible bool) {
	if id == ColName {
		return
	}
	for i := range b.columns {
		if b.columns[i].ID == id {
			b.columns[i].Visible = visible
			break
		}
	}
	b.refreshColumnWidths()
	b.table.Refresh()
	b.settingsChanged()
}

// SetFilter sets a display filter for files and refreshes the current
// directory. Directories are always shown so users can keep navigating.
func (b *Browser) SetFilter(filter func(FileEntry) bool) error {
	b.filter = filter
	dir := b.dir
	return b.loadDir(dir, func(entries []FileEntry) { b.applyListing(dir, entries) }, nil)
}

// SetMultiSelect controls whether regular files can be selected with the
// explicit checkboxes shown by each collection view. Directory activation
// still navigates immediately.
func (b *Browser) SetMultiSelect(enabled bool) {
	b.multi = enabled
	b.clearSelection()
	for _, v := range b.views {
		v.Refresh()
	}
}

// MultiSelect reports whether the browser permits more than one selected file.
func (b *Browser) MultiSelect() bool { return b.multi }

// SortColumn and SortAscending report the current Details-view sort state.
func (b *Browser) SortColumn() ColumnID { return b.sortCol }
func (b *Browser) SortAscending() bool  { return b.sortAsc }

// SetSort sorts the Details view by column id, toggling direction if id is
// already the active sort column. Unknown column IDs are ignored.
func (b *Browser) SetSort(id ColumnID) {
	if !knownColumnID(id) {
		return
	}
	if b.sortCol == id {
		b.sortAsc = !b.sortAsc
	} else {
		b.sortCol = id
		b.sortAsc = true
	}
	sortEntries(b.entries, b.columnByID(id), b.sortAsc)
	b.table.Refresh()
	b.settingsChanged()
}

func (b *Browser) settingsChanged() {
	if b.OnSettingsChanged != nil {
		b.OnSettingsChanged()
	}
}

func (b *Browser) columnByID(id ColumnID) Column {
	for _, col := range b.columns {
		if col.ID == id {
			return col
		}
	}
	return b.columns[0]
}

// applySettings applies loaded persisted state (column visibility/widths,
// sort, show-hidden) to a freshly constructed Browser, then re-lists the
// current directory so the changes take effect. It must be called before
// the dialog is shown, and does not itself trigger OnSettingsChanged.
func (b *Browser) applySettings(s Settings) {
	b.loadSettings(s)
	b.showActiveView()

	if entries, err := listDir(b.dir, b.showHidden, b.filter); err == nil {
		b.applyListing(b.dir, entries)
	}
	b.table.Refresh()
}

// loadSettings copies persisted state into b without re-listing.
func (b *Browser) loadSettings(s Settings) {
	s = normalizeSettings(s)
	b.columns = columnsFromSettings(s.Columns)
	b.sortCol = s.SortColumn
	b.sortAsc = s.SortAscending
	b.showHidden = s.ShowHidden
	b.viewMode = viewModeFromString(s.ViewMode)
	b.refreshColumnWidths()
}

func columnsFromSettings(settings []ColumnSetting) []Column {
	defaults := defaultColumns()
	byID := make(map[ColumnID]Column, len(defaults))
	for _, col := range defaults {
		byID[col.ID] = col
	}

	normalized := normalizeColumnSettings(settings)
	cols := make([]Column, 0, len(normalized))
	for _, cs := range normalized {
		col, ok := byID[cs.ID]
		if !ok {
			continue
		}
		col.Visible = cs.Visible
		if col.ID == ColName {
			col.Visible = true
		}
		col.Width = cs.Width
		cols = append(cols, col)
	}
	if len(cols) == 0 {
		return defaults
	}
	return cols
}

// NavigateTo lists dir, replaces the browser's current contents, and pushes
// dir onto the navigation history (discarding any forward history).
func (b *Browser) NavigateTo(dir string) error {
	dir = filepath.Clean(dir)
	return b.loadDir(dir, func(entries []FileEntry) {
		b.pushHistory(dir)
		b.applyListing(dir, entries)
	}, nil)
}

// Up navigates to the parent of the current directory, if any.
func (b *Browser) Up() error {
	parent := filepath.Dir(b.dir)
	if parent == b.dir {
		return nil
	}
	return b.NavigateTo(parent)
}

// Back navigates to the previous directory in history, if any.
func (b *Browser) Back() error {
	if !b.CanGoBack() {
		return nil
	}
	return b.goToHistoryIndex(b.histIndex - 1)
}

// Forward navigates to the next directory in history, if any.
func (b *Browser) Forward() error {
	if !b.CanGoForward() {
		return nil
	}
	return b.goToHistoryIndex(b.histIndex + 1)
}

// CanGoBack reports whether Back would move to a different directory.
func (b *Browser) CanGoBack() bool {
	return b.histIndex > 0
}

// CanGoForward reports whether Forward would move to a different directory.
func (b *Browser) CanGoForward() bool {
	return b.histIndex < len(b.history)-1
}

// ToggleShowHidden sets whether hidden files/directories are listed and
// re-lists the current directory.
func (b *Browser) ToggleShowHidden(show bool) error {
	b.showHidden = show
	b.settingsChanged()
	dir := b.dir
	return b.loadDir(dir, func(entries []FileEntry) { b.applyListing(dir, entries) }, nil)
}

// ShowHidden reports whether hidden files/directories are currently listed.
func (b *Browser) ShowHidden() bool {
	return b.showHidden
}

func (b *Browser) goToHistoryIndex(idx int) error {
	dir := b.history[idx]
	return b.loadDir(dir, func(entries []FileEntry) {
		b.histIndex = idx
		b.applyListing(dir, entries)
	}, nil)
}

// applyListing updates the browser's displayed contents. It does not touch
// navigation history; callers are responsible for that.
func (b *Browser) applyListing(dir string, entries []FileEntry) {
	// Do not let thumbnails for the previous directory occupy the queue while
	// the newly visible cells are waiting to be populated.
	b.thumbs.CancelPending()
	b.loadSeq++ // a listing applied directly supersedes any pending load
	sortEntries(entries, b.columnByID(b.sortCol), b.sortAsc)
	b.dir = dir
	b.entries = entries
	b.selectedRow = -1
	b.selectedRows = make(map[string]bool)
	b.lastClickRow = -1
	for _, v := range b.views {
		v.UnselectAll()
		v.ScrollToTop()
		v.Refresh()
	}
	if b.OnDirChanged != nil {
		b.OnDirChanged(dir)
	}
	b.selectionChanged()
}

// CurrentDir returns the directory currently being browsed.
func (b *Browser) CurrentDir() string {
	return b.dir
}

// Selected returns the currently highlighted entry, if any.
func (b *Browser) Selected() (FileEntry, bool) {
	if b.selectedRow < 0 || b.selectedRow >= len(b.entries) {
		return FileEntry{}, false
	}
	return b.entries[b.selectedRow], true
}

// SelectedEntries returns selected files in display order. Directories are
// intentionally excluded for Open dialogs; Folder dialogs use CurrentDir.
func (b *Browser) SelectedEntries() []FileEntry {
	// In multi-select mode only explicitly selected files are returned. The
	// active row is merely a keyboard highlight and must not implicitly select
	// a file.
	if b.multi {
		entries := make([]FileEntry, 0, len(b.selectedRows))
		for _, entry := range b.entries {
			if b.selectedRows[entry.Path] && isRegularFileEntry(entry) {
				entries = append(entries, entry)
			}
		}
		return entries
	}
	if len(b.selectedRows) == 0 {
		if entry, ok := b.Selected(); ok && isRegularFileEntry(entry) {
			return []FileEntry{entry}
		}
		return nil
	}
	entries := make([]FileEntry, 0, len(b.selectedRows))
	for _, entry := range b.entries {
		if b.selectedRows[entry.Path] && isRegularFileEntry(entry) {
			entries = append(entries, entry)
		}
	}
	return entries
}

// MoveSelection moves the current row highlight by delta, clamped to the
// current listing. It is used by keyboard navigation.
func (b *Browser) MoveSelection(delta int) {
	if len(b.entries) == 0 {
		return
	}
	index := b.selectedRow
	if index < 0 {
		if delta < 0 {
			index = len(b.entries) - 1
		} else {
			index = 0
		}
	} else {
		index += delta
	}
	if index < 0 {
		index = 0
	}
	if index >= len(b.entries) {
		index = len(b.entries) - 1
	}
	b.selectRow(index)
}

// ToggleFocusedSelection toggles the explicit selection state of the focused
// regular file. In multi-select mode keyboard focus is independent from the
// checked set, so moving focus never changes selection and Space is the
// deliberate toggle action. It reports whether a selection was toggled.
func (b *Browser) ToggleFocusedSelection() bool {
	if !b.multi {
		return false
	}
	entry, ok := b.Selected()
	if !ok || !isRegularFileEntry(entry) {
		return false
	}
	b.setPathSelected(entry.Path, !b.selectedRows[entry.Path])
	return true
}

// ActivateSelected opens the selected directory or activates the selected
// file through OnActivate.
func (b *Browser) ActivateSelected() {
	entry, ok := b.Selected()
	if !ok {
		return
	}
	if entry.IsDir {
		if err := b.NavigateTo(entry.Path); err != nil && b.OnError != nil {
			b.OnError(err)
		}
		return
	}
	if b.OnActivate != nil && isRegularFileEntry(entry) {
		b.OnActivate(entry)
	}
}

// TypeAhead selects the next entry whose name begins with prefix, wrapping
// around from the current selection.
func (b *Browser) TypeAhead(prefix string) bool {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if prefix == "" || len(b.entries) == 0 {
		return false
	}
	start := b.selectedRow + 1
	if start < 0 || start >= len(b.entries) {
		start = 0
	}
	for offset := 0; offset < len(b.entries); offset++ {
		index := (start + offset) % len(b.entries)
		if strings.HasPrefix(strings.ToLower(b.entries[index].Name), prefix) {
			b.selectRow(index)
			return true
		}
	}
	return false
}

func (b *Browser) Refresh() error {
	dir := b.dir
	return b.loadDir(dir, func(entries []FileEntry) { b.applyListing(dir, entries) }, nil)
}

// Content returns the canvas object to embed in a dialog window.
func (b *Browser) Content() fyne.CanvasObject {
	return b.stack
}

// Close releases background resources owned by the browser. A closed browser
// must not be reused.
func (b *Browser) Close() {
	b.closeOnce.Do(func() {
		b.closed = true
		if b.thumbs != nil {
			b.thumbs.Close()
		}
	})
}

// onEntryTapped handles a single-click/tap on entries[index] from whichever
// view widget is currently active (Table, List, or GridWrap all funnel
// through here), tracking selection and detecting double-clicks.
func (b *Browser) onEntryTapped(index int) {
	if index < 0 || index >= len(b.entries) {
		return
	}
	if b.selectingRow {
		return
	}
	b.selectedRow = index

	entry := b.entries[index]
	if entry.IsDir {
		if err := b.NavigateTo(entry.Path); err != nil && b.OnError != nil {
			b.OnError(err)
		}
		return
	}
	if !isRegularFileEntry(entry) {
		// A special filesystem entry may still receive a row click, but it is
		// never a valid Open-dialog selection. Clear any previously selected
		// regular file in single-select mode so callers do not retain stale
		// paths, and notify them of the resulting empty selection just as a
		// regular click does. Multi-select keeps its other valid selections.
		if !b.multi {
			b.clearSelection()
		}
		return
	}
	if b.multi {
		b.selectedRows[entry.Path] = true
	} else {
		b.selectedRows = map[string]bool{entry.Path: true}
	}
	// Collection widgets recycle their cells, so a click in one view must
	// immediately propagate the checked state to every other view as well.
	for _, view := range b.views {
		view.Refresh()
	}
	b.selectionChanged()

	// Keep file activation separate from selection so the Open button remains
	// the explicit action for files. The click timing fields are retained for
	// compatibility with the existing browser state and future activation
	// handling.
	now := time.Now()
	isDoubleClick := index == b.lastClickRow && now.Sub(b.lastClickTime) < doubleClickThreshold
	b.lastClickRow = index
	b.lastClickTime = now
	if !isDoubleClick {
		return
	}
	if b.OnActivate != nil {
		b.OnActivate(entry)
	}
}

// isRegularFileEntry excludes filesystem special entries from Open-dialog
// selection and activation. A zero mode is treated as regular for synthetic
// FileEntry values used by callers and tests.
func isRegularFileEntry(entry FileEntry) bool {
	if entry.IsDir {
		return false
	}
	if entry.Mode != 0 {
		return entry.Mode.IsRegular()
	}
	// Synthetic entries may omit Mode; when a path exists, validate it so a
	// manually supplied special file cannot bypass Open-dialog filtering.
	if info, err := os.Stat(entry.Path); err == nil {
		return info.Mode().IsRegular()
	}
	return true
}

func (b *Browser) selectRow(index int) {
	if index < 0 || index >= len(b.entries) {
		return
	}
	// Keyboard navigation and type-ahead must follow the same selection rules
	// as pointer clicks: filesystem special entries can be highlighted, but
	// they must never become a logical file selection. In single-select mode,
	// clear any previously selected file so Save/Open cannot retain a stale
	// path while the special row is active. Multi-select preserves its other
	// explicit selections.
	entry := b.entries[index]
	if !b.multi && !entry.IsDir && !isRegularFileEntry(entry) {
		// Keep the row highlight on special entries so keyboard navigation can
		// continue past them, while clearing only the logical file selection.
		b.selectedRow = index
		b.selectedRows = make(map[string]bool)
		b.selectingRow = true
		switch b.viewMode {
		case ViewDetails:
			if b.table != nil {
				b.table.Select(widget.TableCellID{Row: index, Col: 0})
			}
		case ViewList:
			if b.list != nil {
				b.list.Select(index)
			}
		default:
			if grid, ok := b.grids[b.viewMode]; ok && grid != nil {
				grid.Select(index)
			}
		}
		b.selectingRow = false
		b.selectionChanged()
		return
	}
	b.selectedRow = index
	if !b.multi {
		if entry.IsDir {
			b.selectedRows = make(map[string]bool)
		} else {
			b.selectedRows = map[string]bool{entry.Path: true}
		}
	}
	b.selectingRow = true
	switch b.viewMode {
	case ViewDetails:
		if b.table != nil {
			b.table.Select(widget.TableCellID{Row: index, Col: 0})
		}
	case ViewList:
		if b.list != nil {
			b.list.Select(index)
		}
	default:
		if grid, ok := b.grids[b.viewMode]; ok && grid != nil {
			grid.Select(index)
		}
	}
	b.selectingRow = false
	b.selectionChanged()
}

func (b *Browser) clearSelection() {
	b.selectedRow = -1
	b.selectedRows = make(map[string]bool)
	for _, v := range b.views {
		v.UnselectAll()
	}
	b.selectionChanged()
}

// setPathSelected updates an explicit multi-selection by stable path. It is
// used by recycled view checkboxes, which must never rely on a row index.
func (b *Browser) setPathSelected(path string, selected bool) {
	if !b.multi {
		return
	}
	var regular bool
	for _, entry := range b.entries {
		if entry.Path == path {
			regular = isRegularFileEntry(entry)
			break
		}
	}
	if !regular {
		return
	}
	if selected {
		b.selectedRows[path] = true
	} else {
		delete(b.selectedRows, path)
	}
	for _, view := range b.views {
		view.Refresh()
	}
	b.selectionChanged()
}

func (b *Browser) selectionChanged() {
	if b.OnSelectionChanged != nil {
		b.OnSelectionChanged()
	}
}
