// fakebin は upgrade のテストで「ダウンロードしたバイナリ」の代わりに
// 実行するダミープログラム。narikiri -v と同じ形式でバージョンを出力する。
package main

import "fmt"

func main() {
	fmt.Println("narikiri version v9.9.9-test")
}
