//go:build !windows

package upgrade

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// swap は実行中のバイナリを新しいものに置き換える。
//
// Unix では実行中のファイルも rename で置き換えられるので、target と同じ
// ディレクトリに一時ファイルを書いて chmod し、os.Rename の原子置換で
// 入れ替える。一時ファイルを target と同じディレクトリに作るのは、
// 別ファイルシステムからの rename が EXDEV で失敗するため。
func swap(target, newBinary string) error {
	dir := filepath.Dir(target)
	dst, err := os.CreateTemp(dir, ".narikiri-upgrade-*")
	if err != nil {
		return fmt.Errorf("置き換え用の一時ファイルを作れない: %w", err)
	}
	tmp := dst.Name()
	abort := func(err error) error {
		dst.Close()
		os.Remove(tmp)
		return err
	}

	src, err := os.Open(newBinary)
	if err != nil {
		return abort(err)
	}
	defer src.Close()

	if _, err := io.Copy(dst, src); err != nil {
		return abort(fmt.Errorf("一時ファイルへの書き込みに失敗: %w", err))
	}
	if err := dst.Chmod(0o755); err != nil {
		return abort(fmt.Errorf("実行権限の設定に失敗: %w", err))
	}
	if err := dst.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("一時ファイルへの書き込みに失敗: %w", err)
	}

	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("バイナリの置き換えに失敗: %w", err)
	}
	return nil
}
