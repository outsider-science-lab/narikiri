package cmd

import (
	"fmt"
	"os"
	"strconv"

	"github.com/outsider-science-lab/narikiri/internal/forge"
)

// parentGitConfigCount は、親の環境の GIT_CONFIG_* に入っている設定の数を返す。
//
// 壊れているとエラーにする。その環境では git がどこでも動かず、「リポジトリの外」と同じ終了コードを返すので、
// 宛先を決める前に見ないと、宛先が無いと取り違える。
func parentGitConfigCount() (int, error) {
	s := os.Getenv("GIT_CONFIG_COUNT")
	if s == "" {
		return 0, nil
	}
	broken := func(why string) error {
		return fmt.Errorf("親の環境の GIT_CONFIG_COUNT が壊れている（%s）。直すか、GIT_CONFIG_COUNT を消してから実行する", why)
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, broken(strconv.Quote(s))
	}
	for i := range n {
		for _, prefix := range []string{"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"} {
			// 空文字は正しい値（credential.helper のリセットなど）なので、有無だけを見る。
			name := prefix + strconv.Itoa(i)
			if _, ok := os.LookupEnv(name); !ok {
				return 0, broken(name + " が無い")
			}
		}
	}
	return n, nil
}

// putGitConfig は、親の n 個の設定の後ろに続く番号で、settings を env に入れる。
// git は同じ名前の設定を番号の順に読むので、credential.helper のリセットは親のヘルパーにも効く。
func putGitConfig(env map[string]string, n int, settings []forge.GitConfig) {
	for i, s := range settings {
		env["GIT_CONFIG_KEY_"+strconv.Itoa(n+i)] = s.Key
		env["GIT_CONFIG_VALUE_"+strconv.Itoa(n+i)] = s.Value
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(n + len(settings))
}
