package cmd

import (
	"slices"
	"testing"
)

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

// 同じ名前が 2 つあると、Unix ではたいてい先のほう（親の環境 = 人間の側）が読まれる。
// 注入する変数は、親にあったものを残さず置き換える。
func TestMergeEnvReplacesParentValue(t *testing.T) {
	parent := []string{"PATH=/bin", "GH_TOKEN=human", "GH_TOKEN_NOTE=keep", "EMPTY="}
	got := mergeEnv(parent, map[string]string{"GH_TOKEN": "bot", "FGJ_TOKEN": "bot"})
	slices.Sort(got)

	want := []string{"EMPTY=", "FGJ_TOKEN=bot", "GH_TOKEN=bot", "GH_TOKEN_NOTE=keep", "PATH=/bin"}
	if !slices.Equal(got, want) {
		t.Errorf("mergeEnv() = %v, want %v", got, want)
	}
}
