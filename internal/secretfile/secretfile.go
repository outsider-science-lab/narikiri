// Package secretfile は、秘密が入ったファイルとディレクトリを所有者だけが
// 触れる形で作り、その状態を検査する。
//
// POSIX ではパーミッションビット（ファイル 0600 / ディレクトリ 0700）、
// Windows では継承を切った DACL（所有者・SYSTEM・Administrators のみ許可）で
// 同じことを行う。OS 差分は secretfile_unix.go / secretfile_windows.go に閉じる。
//
// 締めるのは自分で作るときだけで、既にあるものは Check がエラーにして直し方を
// 示すにとどめる。直す役は chmod / icacls という別の道具に任せる
// （ssh-keygen が新しい鍵を 0600 で作る一方、既存の鍵は直さないのと同じ）。
package secretfile

import (
	"os"
	"path/filepath"
)

// Write は一時ファイルへ書き、所有者だけがアクセスできる状態にしてから rename する。
// 並行して読むプロセスからは、古い内容か新しい内容のどちらかだけが見える。
// アクセス制限は作成と同時に立てるので、一瞬でも緩い状態にならない。
func Write(path string, data []byte) error {
	tmp, err := createTemp(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() {
		if tmp != nil {
			// Windows の createTemp は排他（共有モード 0）で開くので、Close せずに
			// Remove すると失敗して一時ファイルが残る（Close 待ちで GC まで消せない）。
			name := tmp.Name()
			tmp.Close()
			os.Remove(name)
		}
	}()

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
