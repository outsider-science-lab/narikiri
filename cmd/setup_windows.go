package cmd

import (
	"os"

	"golang.org/x/sys/windows"
)

// enableEscapes は、端末でエスケープシーケンスを使えるようにする。restore で元に戻す。
// Windows のコンソールは、頼まないと、シーケンスを文字のまま表示することがある。
func enableEscapes(f *os.File) (restore func(), err error) {
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return nil, err
	}
	if err := windows.SetConsoleMode(h, mode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return nil, err
	}
	return func() { _ = windows.SetConsoleMode(h, mode) }, nil
}
