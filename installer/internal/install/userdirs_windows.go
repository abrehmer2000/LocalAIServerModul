package install

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// currentUserDirs asks Windows for the known folders instead of building
// paths, because Start menu and desktop can be redirected (e.g. to OneDrive).
func currentUserDirs() (UserDirs, error) {
	dirs, err := commonUserDirs()
	if err != nil {
		return UserDirs{}, err
	}
	dirs.LocalAppData = os.Getenv("LOCALAPPDATA")
	if dirs.LocalAppData == "" {
		return UserDirs{}, errors.New("LOCALAPPDATA is not set")
	}
	if dirs.StartMenu, err = windows.KnownFolderPath(windows.FOLDERID_Programs, 0); err != nil {
		return UserDirs{}, err
	}
	if dirs.Desktop, err = windows.KnownFolderPath(windows.FOLDERID_Desktop, 0); err != nil {
		return UserDirs{}, err
	}
	return dirs, nil
}
