package cli

import "golang.org/x/sys/windows"

// openFile has Windows open a file with the program for its kind, and tells how it went. It
// is asked directly: a command line would not take every name of a folder.
func openFile(file string) <-chan error {
	went := make(chan error, 1)
	name, err := windows.UTF16PtrFromString(file)
	if err == nil {
		err = windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), name, nil, nil, windows.SW_SHOWNORMAL)
	}
	went <- err
	return went
}
