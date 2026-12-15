package cli

import (
	"fmt"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/luthorwa/walrus/internal/desktop"
	"github.com/luthorwa/walrus/internal/version"
)

func newDesktopCommand(opts *rootOptions) *cobra.Command {
	parent := &cobra.Command{
		Use:   "desktop",
		Short: "Создать или удалить ярлык на рабочем столе",
	}
	var dir string
	parent.PersistentFlags().StringVar(&dir, "dir", "", "каталог рабочего стола (по умолчанию ~/Desktop или XDG Desktop)")

	manager := func() *desktop.Manager {
		m := opts.desktop
		if m == nil {
			m = desktop.New()
		}
		if dir != "" {
			m.DesktopDir = dir
		}
		return m
	}

	install := &cobra.Command{
		Use:   "install",
		Short: "Создать ярлык Walrus на рабочем столе",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectReadonly("walrus desktop"); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			mgr := manager()
			if version.IsRelease() {
				if res, ierr := opts.selfInstaller().Install(); ierr == nil {
					if opts.desktop == nil {
						mgr.Executable = func() (string, error) { return res.BinaryPath, nil }
					}
					if msg := installNotice(res); msg != "" {
						fmt.Fprintln(out, msg)
					}
				}
			}
			installed, err := mgr.Install()
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Приложение: %s\n", installed.AppPath)
			fmt.Fprintf(out, "Ярлык на рабочем столе: %s\n", installed.ShortcutPath)
			fmt.Fprintln(out, "Двойной клик запустит стенд, откроет терминал и веб-интерфейс http://127.0.0.1:8080.")
			if runtime.GOOS == "linux" {
				fmt.Fprintln(out, "Если система спросит «Разрешить запуск» для ярлыка — подтвердите один раз.")
			}
			return nil
		},
	}
	remove := &cobra.Command{
		Use:   "remove",
		Short: "Удалить ярлык Walrus с рабочего стола",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectReadonly("walrus desktop"); err != nil {
				return err
			}
			path, err := manager().Remove()
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Ярлык удалён: %s\n", path)
			return nil
		},
	}
	parent.AddCommand(install, remove)
	return parent
}
