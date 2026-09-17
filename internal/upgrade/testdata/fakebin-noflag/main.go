// fakebin-noflag は -v を持たないリリースバイナリの代わりをするダミー
// プログラム。cobra の未知フラグ時と同じエラーを出して終了コード 1 で
// 終わる。
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "Error: unknown shorthand flag: 'v' in -v")
	os.Exit(1)
}
