package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
)

func startDesktopDiagnostics() {
	root, err := os.UserConfigDir()
	if err != nil {
		return
	}
	dir := filepath.Join(root, "MacTabInputShareWindows", "logs")
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	path := filepath.Join(dir, "agent.log")
	if stat, err := os.Stat(path); err == nil && stat.Size() > 1024*1024 {
		_ = os.Rename(path, path+".previous")
	}
	if file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, file))
		log.Printf("Input Share agent started; diagnostics: %s", path)
	}
	startCrashDiagnostics(dir)
}
