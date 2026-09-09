// Package atomicfile は、中途半端な内容を読ませないファイル書き込みを提供する。
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write は一時ファイルへ書いてから rename する。
// 並行して読むプロセスからは、古い内容か新しい内容のどちらかだけが見える。
// パーミッションは rename の前に立てるので、一瞬でも緩い状態にならない。
func Write(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if tmp != nil {
			os.Remove(tmp.Name())
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	name := tmp.Name()
	tmp = nil
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
