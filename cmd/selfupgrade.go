package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/upgrade"
)

var selfupgradeForce bool

var selfupgradeCmd = &cobra.Command{
	Use:   "selfupgrade",
	Short: "narikiri 自身を最新リリースに更新する",
	Long: `実行中の narikiri バイナリを、GitHub（github.com/outsider-science-lab/narikiri）の
最新リリースのバイナリ（narikiri-<tag>-<GOOS>-<GOARCH>）で置き換える。

ダウンロードしたバイナリは SHA256SUMS との照合と、-v 出力にバージョンが
含まれることの事前検証を済ませてから、実行中のバイナリと入れ替える。`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		result, err := upgrade.Run(upgrade.Options{Target: exe, Force: selfupgradeForce})
		if err != nil {
			return err
		}
		if result.Skipped {
			fmt.Fprintf(cmd.OutOrStdout(), "すでに最新です（%s）\n", result.Version)
			return nil
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s を %s に更新しました\n", exe, result.Version)
		return nil
	},
}

func init() {
	selfupgradeCmd.Flags().BoolVar(&selfupgradeForce, "force", false, "開発ビルド（dev）でもリリース版で上書きする")
	rootCmd.AddCommand(selfupgradeCmd)
}
