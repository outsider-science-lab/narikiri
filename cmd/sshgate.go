package cmd

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/remote"
)

var sshGateOrigins []string

// sshGateCmd は、git が ssh でつなぐ直前に、通してよい接続先かを判定する関門。
//
// 設定のあるホストへの ssh は forge.HTTPSRewrites が HTTPS に読み替えるので、ここに来るのは
// 読み替えられなかったもの。人間の鍵を使わせてよいのは、フォージでない origin 自身だけ。
// 判定だけをして、ssh は起動しない（sshGateCommand を参照）。
//
// 標準出力は git の通信路なので、何も書かない。
var sshGateCmd = &cobra.Command{
	Use:    "ssh-gate <character> [--origin <URL>]... -- <ssh の引数...>",
	Short:  "git の ssh の接続先を判定する（run が内部で使う）",
	Hidden: true,
	Args:   cobra.MinimumNArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		return sshGate(args[0], sshGateOrigins, args[1:])
	},
}

func init() {
	// URL はカンマを含みうるので、カンマで割る StringSlice は使わない。
	sshGateCmd.Flags().StringArrayVar(&sshGateOrigins, "origin", nil, "通してよい origin の URL")
	rootCmd.AddCommand(sshGateCmd)
}

// sshGate は、git が ssh に渡す引数 args を見て、通してよければ nil を返す。判定できないときも通さない。
func sshGate(name string, origins, args []string) error {
	call, ok := parseSSHArgs(args)
	if !ok {
		return fmt.Errorf("ssh の接続を止めた。引数を読み取れない: %q", args)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("ssh の接続を止めた。%w", err)
	}

	// name のキャラクターに設定が無くても、ほかのキャラクターに設定があるホストはフォージなので通さない。
	for _, c := range cfg.Characters {
		if c == nil {
			continue
		}
		for host := range c.Forges {
			if remote.SameHost(call.Host(), host) {
				return configuredHostError(name, host, call)
			}
		}
	}
	for _, url := range origins {
		if o, ok := remote.ParseSSH(url); ok && call.reaches(o) {
			return nil
		}
	}
	host := call.Host()
	return fmt.Errorf(`%s への ssh の接続を止めた。人間の ssh の鍵で通ってしまうため。
- フォージの別名なら、本来のホストの HTTPS の URL を使う
- フォージでない宛先なら、それを origin にしたリポジトリの中から実行する。origin の URL は <ホスト>:/<絶対パス>、ポートがあれば [<ホスト>:<ポート>]:/<絶対パス> の形で書く（ssh://<ホスト>/a/b や <ホスト>:a/b は、フォージの owner/repo と見分けられない）
- 設定の無いフォージなら、narikiri setup %s --host %s で設定する`, host, name, host)
}

func configuredHostError(name, host string, call sshCall) error {
	// git が使った URL の書き出しは渡ってこないので、引数から組み立て直す。
	prefix := call.Dest + ":"
	if call.Port != "" {
		prefix = "ssh://" + call.Dest + ":" + call.Port + "/"
	} else if strings.Contains(call.command, " '/") {
		prefix = "ssh://" + call.Dest + "/"
	}
	return fmt.Errorf(`%[1]s への ssh の接続を止めた。人間の ssh の鍵で通ってしまうため。HTTPS の URL（https://%[1]s/<owner>/<repo>.git）を使う。
- URL を変えられないとき（submodule など）: narikiri run %[2]s -- git -c %[3]s … の形で実行する。insteadOf= の右には、実際の URL（submodule なら .gitmodules にある）の、パスの手前までを書く
- HTTPS の URL でも止まるとき: git の設定が ssh に書き換えている。git config --show-origin --get-regexp '^url\.' で探して外す`,
		host, name, shellQuote("url.https://"+host+"/.insteadOf="+prefix))
}

// sshCall は、git が ssh を呼ぶときの引数。
type sshCall struct {
	remote.SSHEndpoint        // Path は使わない
	command            string // 相手で実行するコマンド。例 git-upload-pack '/srv/git/repo.git'
}

// parseSSHArgs は、git（connect.c）が ssh・plink・tortoiseplink に渡す引数を読む。
// 接続先を変えるオプション（-o ProxyCommand など）を見落とさないよう、知らないものがあれば false を返す。
func parseSSHArgs(args []string) (sshCall, bool) {
	var call sshCall
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		n := 1
		switch a := args[0]; {
		case a == "-4" || a == "-6" || a == "-batch" || strings.HasPrefix(a, "-oSendEnv="):
		case a == "-o" && len(args) > 1 && strings.HasPrefix(args[1], "SendEnv="):
			n = 2
		case (a == "-p" || a == "-P") && len(args) > 1 && call.Port == "":
			call.Port = args[1]
			n = 2
		default:
			return sshCall{}, false
		}
		args = args[n:]
	}
	// ssh は接続先を ssh://user@host:port の形でも読む。git はその形では渡さない。
	if len(args) != 2 || args[0] == "" || strings.Contains(args[0], "/") {
		return sshCall{}, false
	}
	call.Dest, call.command = args[0], args[1]
	return call, true
}

// reaches は、call が o のリポジトリにつなぐものかを返す。
// コマンドの名前は見ない。--upload-pack や git archive で変わる。
func (call sshCall) reaches(o remote.SSHEndpoint) bool {
	return call.Dest == o.Dest && call.Port == o.Port && strings.HasSuffix(call.command, " "+gitQuote(o.Path))
}

// gitQuote は、git（quote.c）が ssh の相手に渡すパスと同じ書き方で s を引用する。shellQuote と違い、! も逃がす。
func gitQuote(s string) string {
	return "'" + strings.NewReplacer("'", `'\''`, "!", `'\!'`).Replace(s) + "'"
}

// nonForgeOrigins は、remotes の origin のうち、手元の ssh でつないでよい、フォージでないものの URL を返す。
func nonForgeOrigins(remotes []remote.Remote) []string {
	var urls []string
	for _, r := range remotes {
		if _, ssh := remote.ParseSSH(r.URL); r.Name == "origin" && ssh && !remote.Parse(r.URL).IsForge() && !slices.Contains(urls, r.URL) {
			urls = append(urls, r.URL)
		}
	}
	return urls
}

// sshGatePrefix は、sshGateCommand の書き出し。入れ子の run は、これを見て自分の関門に入れ替える。
const sshGatePrefix = `narikiri_ssh() { `

// sshGateCommand は、GIT_SSH_COMMAND に入れる、関門を通してから realSSH を呼ぶコマンドを組み立てる。
//
// 通してよい origins は、起動時に決めて渡す。git は ssh を呼ぶときに GIT_DIR や GIT_CONFIG_COUNT を消すので、
// 関門の中で読み直すと、違う答えになる。
//
// realSSH は sh の断片なので、narikiri からではなく、git が起動した sh にそのまま実行させる。
// narikiri を起動できなかったときも、|| exit で止まる。
func sshGateCommand(name string, origins []string, realSSH string) (string, error) {
	self, err := selfCommand()
	if err != nil {
		return "", err
	}
	gate := self + " ssh-gate " + shellQuote(name)
	then := "exit 1"
	for _, url := range origins {
		gate += " --origin " + shellQuote(url)
		// git が "$@" を足すのと同じ形にして、「false #」のような値も同じに動かす。
		then = "eval " + shellQuote(realSSH+` "$@"`)
	}
	return sshGatePrefix + gate + ` -- "$@" </dev/null || exit; ` + then + `; }; narikiri_ssh`, nil
}
