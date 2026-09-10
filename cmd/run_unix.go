//go:build !windows

package cmd

import "syscall"

// プロセスごと置き換える。ラッパーが親として残らないので、
// シグナルも終了コードもコマンド自身のものがそのまま伝わる。
func execCommand(path string, args []string, environ []string) error {
	return syscall.Exec(path, args, environ)
}
