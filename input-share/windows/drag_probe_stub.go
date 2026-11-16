//go:build !windows

package main

import "errors"

func runNativeDragProbe(string) error {
	return errors.New("Windows OLE drag probe requires Windows; use the Mac app's --native-drag-probe for AppKit")
}
