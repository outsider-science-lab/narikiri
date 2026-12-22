package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

var tokenCmd = &cobra.Command{
	Use:   "token <character>",
	Short: "宛先の認証トークンを標準出力に出す",
	Long: `宛先の認証トークンを出す。

値が端末とスクロールバックに残るので、宛先の確認だけなら resolve を使う。`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		plan, err := resolvePlan(args[0], nil)
		if err != nil {
			return err
		}
		cache, err := tokencache.New()
		if err != nil {
			return err
		}
		token, err := plan.Token(ctx(), cache)
		if err != nil {
			return err
		}
		if token == "" {
			return errors.New("この宛先には認証トークンが無い（フォージ無し、または未設定のホスト）")
		}
		fmt.Fprintln(cmd.OutOrStdout(), token)
		return nil
	},
}

func init() {
	addTargetFlags(tokenCmd)
	rootCmd.AddCommand(tokenCmd)
}
