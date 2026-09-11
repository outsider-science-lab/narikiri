// Package secretfile は、秘密が入ったファイルとディレクトリを所有者だけが
// 触れる形で作り、その状態を検査する。
//
// POSIX ではパーミッションビット（ファイル 0600 / ディレクトリ 0700）、
// Windows では継承を切った DACL（所有者・SYSTEM・Administrators のみ許可）で
// 同じことを行う。OS 差分は secretfile_unix.go / secretfile_windows.go に閉じる。
package secretfile

import (
	"os"
	"path/filepath"
)

// LooseError は、Check がファイルを検査できたうえで、所有者以外から触れる状態だと
// 確認した場合に返す（POSIX のパーミッションビット、Windows の DACL のいずれで
// 判明したかを問わない）。Write で書き戻せば直る。
//
// これと区別すべきは「検査そのものができなかった」場合（Windows で
// GetNamedSecurityInfo が失敗した、POSIX で os.Stat が NotExist 以外の理由で
// 失敗した、など）で、そちらは LooseError で包まず生のエラーのまま返す。
// 書き戻しても直る保証が無いものを「緩いから直る」扱いにしないための区別。
type LooseError struct {
	err error
}

func (e *LooseError) Error() string { return e.err.Error() }
func (e *LooseError) Unwrap() error { return e.err }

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
