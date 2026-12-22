package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/forge"
	"github.com/outsider-science-lab/narikiri/internal/remote"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// credentialCmd は、run が git に登録する credential helper（gitcredentials(7)）。
//
// git は、認証を求められるたびに、接続先のホストとリポジトリを標準入力で渡してくる。
// run を起動した時点の宛先ではなく、これを見て選ぶので、スクリプトの中で別のリポジトリに
// 触っても、そのホストの、その owner のトークンだけが渡る。
var credentialCmd = &cobra.Command{
	Use:    "credential <character> <get|store|erase>",
	Short:  "git の credential helper（run が内部で使う）",
	Hidden: true,
	Args:   cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if args[1] != "get" {
			return nil // トークンは設定とキャッシュにあるので、git から覚えたり消したりするものは無い
		}
		return credentialGet(args[0], cmd.InOrStdin(), cmd.OutOrStdout())
	},
}

func init() {
	rootCmd.AddCommand(credentialCmd)
}

func credentialGet(name string, in io.Reader, out io.Writer) error {
	host, path, err := readCredentialRequest(in)
	if err != nil {
		return err
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	c, err := cfg.Character(name)
	if err != nil {
		return err
	}
	cache, err := tokencache.New()
	if err != nil {
		return err
	}
	user, token, err := forge.Resolve(c, remote.FromCredential(host, path)).Credential(ctx(), cache)
	if err != nil {
		return fmt.Errorf("%s/%s に渡す認証が無い: %w", host, path, err)
	}
	_, err = fmt.Fprintf(out, "username=%s\npassword=%s\n", user, token)
	return err
}

// readCredentialRequest は、git が helper に渡す key=value の並びから host と path を読む。
func readCredentialRequest(in io.Reader) (host, path string, err error) {
	sc := bufio.NewScanner(in)
	for sc.Scan() && sc.Text() != "" {
		switch k, v, _ := strings.Cut(sc.Text(), "="); k {
		case "host":
			host = v
		case "path":
			path = v
		}
	}
	if err := sc.Err(); err != nil {
		return "", "", err
	}
	if host == "" {
		return "", "", errors.New("git から接続先のホストが渡されなかった")
	}
	return host, path, nil
}

// credentialHelper は、git の credential.helper に登録するコマンドを組み立てる。
//
// トークンを出せなかったとき（narikiri を起動できなかったときも含む）は quit=1 を返して git を止める。
// 何も返さないと、git は GIT_ASKPASS（エディタが人間の資格情報を返すことがある）に聞きに行く。
func credentialHelper(name string) (string, error) {
	self, err := selfCommand()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`!f() { %s credential %s "$1" || echo quit=1; }; f`, self, shellQuote(name)), nil
}

// selfCommand は、git が sh で narikiri 自身を同じ設定ファイルで呼び戻すための、コマンドの書き出しを返す。
// PATH や、git を動かす場所に左右されないよう、絶対パスで書く。
func selfCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cfg, err := filepath.Abs(configPath)
	if err != nil {
		return "", err
	}
	return shellQuote(filepath.ToSlash(exe)) + " --config " + shellQuote(filepath.ToSlash(cfg)), nil
}

// shellQuote は s を sh の 1 つの引数として書く。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
