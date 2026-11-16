//go:build go1.23

package main

import (
	"os"
	"path/filepath"
	"runtime/debug"
)

func startCrashDiagnostics(dir string) {
	file, err := os.OpenFile(filepath.Join(dir, "crash.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer file.Close()
	_ = debug.SetCrashOutput(file, debug.CrashOptions{})
}
