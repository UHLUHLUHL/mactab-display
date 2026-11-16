//go:build !windows

package main

import "errors"

type unsupportedDisplays struct{}

func newDisplayBackend() displayBackend { return unsupportedDisplays{} }
func (unsupportedDisplays) snapshot() ([]byte, error) {
	return nil, errors.New("화면 구성 제어는 Windows에서만 사용할 수 있습니다")
}
func (unsupportedDisplays) split(string) error   { return errors.New("Windows가 아닙니다") }
func (unsupportedDisplays) restore([]byte) error { return errors.New("Windows가 아닙니다") }
func (unsupportedDisplays) input(string) (uint32, error) {
	return 0, errors.New("DDC/CI 조회는 Windows에서 사용할 수 있습니다")
}
func (unsupportedDisplays) setInput(string, uint32) error {
	return errors.New("Windows가 아닙니다")
}
func (unsupportedDisplays) active(string) (bool, error) {
	return false, errors.New("Windows가 아닙니다")
}
