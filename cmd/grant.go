package cmd

import (
	"fmt"

	forgejo "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v3"
	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/as-character/internal/character"
)

var grantCmd = &cobra.Command{
	Use:   "grant <character> --repo <owner>/<repo>",
	Short: "Forgejo のリポジトリに bot を collaborator として追加する",
	Long: `Forgejo の bot は、対象リポジトリの collaborator でないと private リポジトリを
読めず、PR も作れない（"The target couldn't be found." で落ちる）。人間の token で
書き込み権限の collaborator として追加する。

GitHub では App のインストールがこれに相当するので、このコマンドは要らない。`,
	Example: `  as-character grant sakurai-koto --repo outsider-science-lab/narikiri --host code.ledyba.org`,
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		plan, err := resolvePlan(args[0])
		if err != nil {
			return err
		}
		if plan.Kind() != character.KindForgejo {
			return fmt.Errorf("Forgejo のホストでのみ使う（判定された宛先: %s / %s）", plan.Target.Host, orDash(string(plan.Kind())))
		}
		if plan.Target.Owner == "" || plan.Target.Repo == "" {
			return fmt.Errorf("--repo <owner>/<repo> が要る")
		}

		token, err := humanToken(plan.Target.Host)
		if err != nil {
			return err
		}
		cl, err := forgejo.NewClient("https://"+plan.Target.Host, forgejo.SetToken(token))
		if err != nil {
			return err
		}

		perm := forgejo.AccessModeWrite
		if _, err := cl.AddCollaborator(plan.Target.Owner, plan.Target.Repo, plan.Forge.Login,
			forgejo.AddCollaboratorOption{Permission: &perm}); err != nil {
			return fmt.Errorf("collaborator に追加できない: %w", err)
		}

		fmt.Fprintf(cmd.OutOrStdout(), "%s を %s/%s の collaborator (write) にしたでケロ🐸\n",
			plan.Forge.Login, plan.Target.Owner, plan.Target.Repo)
		return nil
	},
}

func init() {
	addTargetFlags(grantCmd)
	rootCmd.AddCommand(grantCmd)
}
