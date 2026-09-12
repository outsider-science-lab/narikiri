// Package version は narikiri のバージョン文字列を保持する。
package version

import "runtime/debug"

// Version はリリースビルドで -ldflags -X により埋め込まれるタグ名（例: v0.1.1）。
// 埋め込まれないビルド（go run、ソースからの go install など）では "dev" のまま。
var Version = "dev"

// String は "narikiri -v" / "narikiri --version" で表示するバージョン文字列を返す。
// Version が埋め込まれていればそれをそのまま返し、埋め込まれていなければ
// go build が付与する VCS スタンプからコミット情報を添えて返す。
func String() string {
	if Version != "dev" {
		return Version
	}
	rev, dirty, ok := vcsRevision()
	if !ok {
		return Version
	}
	if dirty {
		return Version + "+" + rev + "-dirty"
	}
	return Version + "+" + rev
}

func vcsRevision() (rev string, dirty bool, ok bool) {
	bi, readOK := debug.ReadBuildInfo()
	if !readOK {
		return "", false, false
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
			if len(rev) > 12 {
				rev = rev[:12]
			}
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	return rev, dirty, rev != ""
}
