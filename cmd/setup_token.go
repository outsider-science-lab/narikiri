package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	forgejo "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v3"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/outsider-science-lab/narikiri/internal/config"
)

var setupTokenCmd = &cobra.Command{
	Use:   "token --host <host>",
	Short: "setup で使う Forgejo の管理者の token を保存する",
	Long: `setup が bot のアカウントを用意するときに使う、サイトの管理者の token を保存する。
write:admin と read:user スコープの token が要る。

token は端末で聞く（入力は表示しない）。パイプで渡せば、1 行目を読む。
Forgejo で使えることを確かめてから、設定ファイルと同じディレクトリの admin_config.yaml に、
ホストごとに書く。NARIKIRI_ADMIN_TOKEN があれば、setup は保存したものよりそちらを使う。`,
	Example: `  narikiri setup token --host code.ledyba.org`,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if flagHost == "" || flagHost == "github.com" {
			return errors.New("--host に Forgejo のホストを渡す")
		}
		token, err := readAdminToken(cmd)
		if err != nil {
			return fmt.Errorf("token を読めない: %w", err)
		}
		if token == "" {
			return errors.New("token が空")
		}
		if err := checkAdminToken(flagHost, token); err != nil {
			return err
		}

		path := config.AdminPath(configPath)
		if err := config.SaveAdminToken(path, flagHost, token); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s を書いたでケロ🐸\n", path)
		return nil
	},
}

// readAdminToken は token を読む。コマンドライン引数では、ps とシェル履歴に残るので受け取らない。
func readAdminToken(cmd *cobra.Command) (string, error) {
	if in, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(in.Fd())) {
		fmt.Fprintf(cmd.ErrOrStderr(), "%s の管理者の token（入力は表示されない）: ", flagHost)
		buf, err := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(cmd.ErrOrStderr())
		return strings.TrimSpace(string(buf)), err
	}
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return strings.TrimSpace(line), err
}

// checkAdminToken は、token が管理者のもので、setup に要るスコープがあるかを確かめる。
// 書き込みのスコープは、何かを書かないと確かめられないので、読めることまでを見る。
//
// 401 のメッセージには送った token がそのまま含まれる
// （https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので、SDK の生メッセージは出さない。
func checkAdminToken(host, token string) error {
	client, err := forgejo.NewClient(apiScheme(host)+"://"+host, forgejo.SetToken(token))
	if err != nil {
		return fmt.Errorf("%s に接続できないか、token が無効", host)
	}
	if _, _, err := client.GetMyUserInfo(); err != nil {
		return fmt.Errorf("%s でこの token を使えない（read:user スコープが要る）", host)
	}
	if _, _, err := client.AdminListUsers(forgejo.AdminListUsersOptions{ListOptions: forgejo.ListOptions{PageSize: 1}}); err != nil {
		return fmt.Errorf("%s の管理者の操作に、この token を使えない（サイトの管理者の、write:admin スコープの token が要る）", host)
	}
	return nil
}

func init() {
	setupTokenCmd.Flags().StringVar(&flagHost, "host", "", "token を使う Forgejo のホスト（例 code.ledyba.org）")
	setupCmd.AddCommand(setupTokenCmd)
}
