//go:build !windows

package cmd

import "os"

// enableEscapes は、端末でエスケープシーケンスを使えるようにする。Windows のほかでは、初めから使える。
func enableEscapes(*os.File) (restore func(), err error) { return func() {}, nil }
