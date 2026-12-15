package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/luthorwa/walrus/internal/stand"
	"github.com/luthorwa/walrus/internal/version"
)

// ExitError позволяет командам вернуть свой код выхода без лишнего текста.
type ExitError struct {
	Code   int
	Silent bool
	Err    error
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return ""
}

func (e *ExitError) ExitCode() int { return e.Code }

// IsSilent сообщает, что ошибка уже объяснена пользователю выводом команды.
func IsSilent(err error) bool {
	var e *ExitError
	return errors.As(err, &e) && e.Silent
}

func newStartCommand(opts *rootOptions) *cobra.Command {
	var build, pull bool
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Запустить стенд и веб-интерфейс",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectReadonly("walrus start"); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			printWelcome(out, useColor(out))
			autoInstallInPath(out, opts)
			return opts.manager(out).Start(cmd.Context(), stand.StartOptions{
				Build: build,
				Pull:  pull,
			})
		},
	}
	cmd.Flags().BoolVar(&build, "build", false, "пересобрать образы стенда перед запуском")
	cmd.Flags().BoolVar(&pull, "pull", false, "загрузить образы стенда из registry")
	return cmd
}

func newStopCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Остановить стенд, сохранив данные",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectReadonly("walrus stop"); err != nil {
				return err
			}
			return opts.manager(cmd.OutOrStdout()).Stop(cmd.Context())
		},
	}
}

func newRestartCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Перезапустить стенд и дождаться готовности",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectReadonly("walrus restart"); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			printWelcome(out, useColor(out))
			autoInstallInPath(out, opts)
			return opts.manager(out).Restart(cmd.Context())
		},
	}
}

func newStatusCommand(opts *rootOptions) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Показать состояние Docker, стенда, кластера и сессии",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			st, err := opts.manager(out).Status(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				_ = enc.Encode(st)
			} else {
				fmt.Fprint(out, stand.FormatStatus(st))
			}
			if code := st.ExitCode(); code != 0 {
				return &ExitError{Code: code, Silent: true}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "вывести состояние в JSON")
	return cmd
}

func newVersionCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Показать версию walrus",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintf(cmd.OutOrStdout(), "walrus %s\n", version.String())
			return nil
		},
	}
}
