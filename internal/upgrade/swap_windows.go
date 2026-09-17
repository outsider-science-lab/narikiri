//go:build windows

package upgrade

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// swap は実行中のバイナリを新しいものに置き換える。
//
// minio/selfupdate と同じ方式（実行中 exe は rename 可能・削除不可）:
//  1. .<名前>.new に新バイナリを書く（書き終わったら Close する。
//     開いたままだと rename できない）
//  2. target を .<名前>.old に rename する
//  3. .new を target に rename する
//  4. .old を削除する。実行中 exe の削除は失敗するので、無視して続行する
//     （minio は隠し属性にするが、ここでは削除の失敗を無視するだけにする）
//  5. 最終 rename が失敗したら .old を元に戻すロールバックを試みる
//
// .new / .old は必ず target と同じディレクトリに作る。別ファイルシステム
// からの rename は EXDEV で失敗するため。
func swap(target, newBinary string) error {
	dir := filepath.Dir(target)
	name := filepath.Base(target)
	newPath := filepath.Join(dir, "."+name+".new")
	oldPath := filepath.Join(dir, "."+name+".old")

	src, err := os.Open(newBinary)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.Create(newPath)
	if err != nil {
		return fmt.Errorf("%s を作れない: %w", filepath.Base(newPath), err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		os.Remove(newPath)
		return fmt.Errorf("新バイナリの書き込みに失敗: %w", err)
	}
	if err := dst.Close(); err != nil {
		os.Remove(newPath)
		return fmt.Errorf("新バイナリの書き込みに失敗: %w", err)
	}

	if err := os.Rename(target, oldPath); err != nil {
		os.Remove(newPath)
		return fmt.Errorf("実行中バイナリの退避に失敗: %w", err)
	}
	if err := os.Rename(newPath, target); err != nil {
		// ロールバックを試みる。失敗しても元のエラーを優先して返す。
		os.Rename(oldPath, target)
		return fmt.Errorf("新しいバイナリへの置き換えに失敗: %w", err)
	}
	// 実行中の exe の削除は失敗する。無視して続行する。
	os.Remove(oldPath)
	return nil
}
