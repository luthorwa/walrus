package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/luthorwa/walrus/internal/update"
)

func newUpdateCommand(opts *rootOptions) *cobra.Command {
	var check, force bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Обновить walrus до последней версии",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectReadonly("walrus update"); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			client := opts.updateClient
			if client == nil {
				client = update.New()
			}
			res, err := client.Check(cmd.Context())
			if err != nil {
				return fmt.Errorf("проверка обновлений: %w", err)
			}
			current := res.Current
			if current == "" {
				current = "dev"
			}
			if check {
				if res.Available {
					fmt.Fprintf(out, "Доступно обновление: %s -> %s\n", current, res.Latest)
				} else {
					fmt.Fprintf(out, "Установлена последняя версия: %s\n", res.Latest)
				}
				return nil
			}
			if !res.Available && !force {
				fmt.Fprintf(out, "Установлена последняя версия: %s\n", res.Latest)
				return nil
			}
			target, err := client.ExecutablePath()
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Скачиваю %s (%s -> %s)...\n", res.AssetName, current, res.Latest)
			if err := client.Install(cmd.Context(), res, target); err != nil {
				return err
			}
			fmt.Fprintf(out, "Walrus обновлён до %s (%s).\n", strings.TrimPrefix(res.Latest, "v"), target)
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "только проверить наличие новой версии")
	cmd.Flags().BoolVar(&force, "force", false, "переустановить последнюю версию даже если она уже установлена")
	return cmd
}
