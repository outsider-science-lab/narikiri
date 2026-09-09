package cmd

import "testing"

// GH_TOKEN / FGJ_TOKEN にホスト名は入っていないので、内側のコマンドが別ホストを
// 指していると、そのトークンが別サーバーへ送られてしまう。実行前に止める。
func TestCheckHostMismatch(t *testing.T) {
	tests := []struct {
		name     string
		resolved string
		argv     []string
		wantErr  bool
	}{
		{"ホストが一致していれば通す", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "--hostname", "code.ledyba.org"}, false},
		{"--hostname が無ければ通す", "code.ledyba.org",
			[]string{"fgj", "pr", "list"}, false},
		{"ずれていたら止める", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "--hostname", "git.example.com"}, true},
		{"= 形式でも止める", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "--hostname=git.example.com"}, true},
		{"フォージ無しの宛先は判定しない", "",
			[]string{"fgj", "pr", "list", "--hostname", "git.example.com"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkHostMismatch(tt.resolved, tt.argv)
			if (err != nil) != tt.wantErr {
				t.Errorf("checkHostMismatch() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
