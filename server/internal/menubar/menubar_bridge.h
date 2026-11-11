#pragma once

// Runs NSApplication on the calling (main) thread; never returns.
void MBRun(void);
// Replaces the menu with the JSON item tree (see menubar.go Item). Any thread.
void MBSetMenu(const char *json);
// Sets the status item's title symbol: 0 idle, 1 connected, 2 needs attention. Any thread.
void MBSetIcon(int state);
// Shows a pairing alert and blocks the caller until it is answered or times out. Not on the main thread.
int MBApprove(const char *title, const char *message, int timeoutSec);
// Opens a URL (System Settings panes).
void MBOpenURL(const char *url);
// Login Items: set < 0 only reads; 0 removes, 1 adds. Returns 1 when MacTab is
// enabled to open at login. Any thread.
int MBLoginItem(int set);
