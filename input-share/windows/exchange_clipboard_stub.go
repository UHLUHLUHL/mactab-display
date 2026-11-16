//go:build !windows

package main

import "errors"

type unavailableExchangeClipboard struct{}

func newNativeClipboard() exchangeClipboard                        { return &unavailableExchangeClipboard{} }
func (*unavailableExchangeClipboard) read() (localClipboard, bool) { return localClipboard{}, false }
func (*unavailableExchangeClipboard) generation() uint64           { return 0 }
func (*unavailableExchangeClipboard) apply(readyClipboard) (uint64, error) {
	return 0, errors.New("native_clipboard_unavailable")
}
func (*unavailableExchangeClipboard) close() {}
func exchangePasteTarget() uint64            { return 0 }
