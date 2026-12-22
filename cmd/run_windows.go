//go:build windows

package cmd

import (
	"errors"
	"os"
	"os/exec"
)

// Windows の syscall.Exec はスタブで EWINDOWS を返すだけなので、プロセス置換ができない。
// 子プロセスとして起動し、ラッパーが終了を待つ形になる。ラッパーが親として残る分、
// シグナルは Unix 版のようにコマンド自身へそのまま伝わらない。終了コードだけは
// exec.ExitError から取り出して伝播する。
func execCommand(path string, args []string, environ []string) error {
	c := exec.Command(path, args[1:]...)
	c.Args = args // argv[0] を保つ
	c.Env = environ
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	// 126 は「コマンドは実行されていない」と読むので、起動した後の失敗には付けない。
	if err := c.Start(); err != nil {
		return &codedError{exitCannotRun, err}
	}
	if err := c.Wait(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			os.Exit(ee.ExitCode())
		}
		return err
	}
	return nil
}
