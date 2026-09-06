package cmd

import (
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/as-character/internal/character"
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "キャラクターと、設定済みのホストを並べる",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		names, err := character.List(charactersDir)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		for _, name := range names {
			c, err := character.Load(charactersDir, name)
			if err != nil {
				fmt.Fprintf(out, "%s\t(設定を読めない: %v)\n", name, err)
				continue
			}
			hosts := make([]string, 0, len(c.Forges))
			for host, f := range c.Forges {
				hosts = append(hosts, fmt.Sprintf("%s (%s)", host, f.Kind))
			}
			sort.Strings(hosts)
			fmt.Fprintf(out, "%s\n", name)
			for _, h := range hosts {
				fmt.Fprintf(out, "  %s\n", h)
			}
		}
		return nil
	},
}

func init() { rootCmd.AddCommand(listCmd) }
