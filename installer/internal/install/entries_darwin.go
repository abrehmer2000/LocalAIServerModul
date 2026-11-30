package install

// On macOS the application bundle in ~/Applications is the entry: Launchpad
// and Spotlight list it, and moving it to the Trash uninstalls it.

// CreateEntries has nothing to add on macOS.
func CreateEntries(Layout) error { return nil }

// RemoveEntries has nothing to remove on macOS.
func RemoveEntries(Layout) error { return nil }
