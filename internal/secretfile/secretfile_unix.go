//go:build !windows

package secretfile

import (
	"fmt"
	"os"
)

// createTemp は dir の下に、所有者だけが読み書きできる一時ファイルを作る。
func createTemp(dir string) (*os.File, error) {
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return nil, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		name := tmp.Name()
		tmp.Close()
		os.Remove(name)
		return nil, err
	}
	return tmp, nil
}

// MkdirAll は path を 0700 で作る（途中の階層も含む）。
func MkdirAll(path string) error {
	return os.MkdirAll(path, 0o700)
}

// Check は path が所有者以外から読み書きできないか確かめる。os.Stat が
// NotExist 以外の理由で失敗した場合は、検査できなかったことがわかるよう
// LooseError で包まずそのまま返す（緩いと確認できたわけではないため）。
func Check(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return &LooseError{err: fmt.Errorf("%s が所有者以外から読める（%o）。`chmod 600 %s` で直す", path, perm, path)}
	}
	return nil
}
