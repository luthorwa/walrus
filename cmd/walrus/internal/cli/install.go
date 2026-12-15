package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/luthorwa/walrus/internal/selfinstall"
	"github.com/luthorwa/walrus/internal/version"
)

func installNotice(res selfinstall.Result) string {
	switch {
	case res.PathUpdated:
		return fmt.Sprintf("Walrus установлен: %s\nPATH добавлен в %s — откройте новый терминал, чтобы команда walrus была доступна.", res.BinaryPath, res.RCPath)
	case res.BinaryCopied:
		return fmt.Sprintf("Walrus установлен: %s", res.BinaryPath)
	default:
		return ""
	}
}

// autoInstallInPath при первом запуске релизного бинарника ставит его в
// ~/.local/bin и настраивает PATH, чтобы дальше можно было писать просто
// `walrus start`.
func autoInstallInPath(out io.Writer, opts *rootOptions) {
	if !version.IsRelease() {
		return
	}
	res, err := opts.selfInstaller().Install()
	if err != nil {
		return
	}
	if msg := installNotice(res); msg != "" {
		fmt.Fprintln(out, msg)
	}
}

func newInstallCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Установить walrus в ~/.local/bin и добавить его в PATH",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectReadonly("walrus install"); err != nil {
				return err
			}
			res, err := opts.selfInstaller().Install()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Walrus установлен: %s\n", res.BinaryPath)
			switch {
			case res.PathUpdated:
				fmt.Fprintf(out, "PATH добавлен в %s\n", res.RCPath)
				fmt.Fprintf(out, "Откройте новый терминал или выполните: source %s\n", res.RCPath)
			case res.AlreadyInPath:
				fmt.Fprintln(out, "Каталог уже находится в PATH.")
			case res.RCPath != "":
				fmt.Fprintf(out, "PATH уже настроен в %s\n", res.RCPath)
			}
			return nil
		},
	}
}
