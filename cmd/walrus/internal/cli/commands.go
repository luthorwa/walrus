package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/store"
)

const (
	listHeader   = "ID\tTITLE\tDESCRIPTION\tBEST"
	bestTimeDash = "-"
)

type rootOptions struct {
	scenariosDir string
	stateDB      string
	nodeSpecs    []string
	nodes        map[string]int
	in           io.Reader
	out          io.Writer
	errOut       io.Writer
}

// Execute собирает root-команду и запускает её с обработкой SIGINT.
func Execute() error {
	opts := &rootOptions{in: os.Stdin, out: os.Stdout, errOut: os.Stderr}

	root := &cobra.Command{
		Use:          "walrus",
		Short:        "Тренажёр сценариев отказа для PostgreSQL DBA",
		SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			nodes, err := runner.ParseNodeOverrides(opts.nodeSpecs)
			if err != nil {
				return err
			}
			opts.nodes = nodes
			opts.scenariosDir = resolveScenariosDir(opts.scenariosDir)
			return nil
		},
	}
	root.SetIn(opts.in)
	root.SetOut(opts.out)
	root.SetErr(opts.errOut)

	pf := root.PersistentFlags()
	pf.StringVar(&opts.scenariosDir, "scenarios-dir", "", "каталог со сценариями (по умолчанию ищется ./scenarios, затем рядом с бинарником и в <prefix>/share/walrus/scenarios)")
	pf.StringVar(&opts.stateDB, "state-db", "", "путь к SQLite с состоянием (по умолчанию ~/.walrus/state.db)")
	pf.StringArrayVar(&opts.nodeSpecs, "node", nil, "переопределение узла name=port (можно несколько раз)")

	root.AddCommand(
		newListCommand(opts),
		newRunCommand(opts),
		newConnectCommand(opts),
		newResetCommand(opts),
		newLintCommand(opts),
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return root.ExecuteContext(ctx)
}

// newListCommand печатает таблицу сценариев и лучших времён.
func newListCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "Список сценариев и лучших времён",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			scs, err := runner.LoadScenarios(opts.scenariosDir)
			if err != nil {
				return err
			}
			st, err := store.Open(opts.stateDB)
			if err != nil {
				return err
			}
			defer st.Close()

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, listHeader)
			for _, sc := range scs {
				best := bestTimeDash
				bt, err := st.GetBestTime(sc.StorageKey())
				switch {
				case err == nil && bt != nil:
					best = fmt.Sprintf("%s (%d подсказок)", runner.FormatSeconds(bt.BestSeconds), bt.HintsUsed)
				case err != nil:
					return err
				}
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", sc.ID, sc.Title, sc.Description, best)
			}
			return tw.Flush()
		},
	}
}

// newLintCommand печатает нефатальные эвристические предупреждения по сценариям.
func newLintCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "lint [id|title]",
		Short: "Эвристические предупреждения по сценариям",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return lintScenarios(cmd.OutOrStdout(), opts.scenariosDir, args)
		},
	}
}

func lintScenarios(out io.Writer, dir string, args []string) error {
	scs, err := runner.LoadScenarios(dir)
	if err != nil {
		return err
	}

	selected := scs
	if len(args) == 1 {
		sc, err := runner.FindScenario(scs, args[0])
		if err != nil {
			return err
		}
		selected = []*scenario.Scenario{sc}
	}

	total := 0
	for _, sc := range selected {
		warnings := sc.Lint()
		if len(warnings) == 0 {
			continue
		}
		fmt.Fprintf(out, "%d  %s\n", sc.ID, sc.Title)
		for _, w := range warnings {
			fmt.Fprintf(out, "  - %s\n", w)
		}
		fmt.Fprintln(out)
		total += len(warnings)
	}

	if total == 0 {
		fmt.Fprintln(out, "Предупреждений нет.")
		return nil
	}
	fmt.Fprintf(out, "Всего предупреждений: %d.\n", total)
	return nil
}

// newRunCommand запускает один сценарий.
func newRunCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "run <id|title|random>",
		Short: "Запустить сценарий по id, title или случайный",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectReadonly("walrus run"); err != nil {
				return err
			}
			return runner.Run(cmd.Context(), runner.Options{
				ScenariosDir: opts.scenariosDir,
				StateDB:      opts.stateDB,
				Nodes:        opts.nodes,
				In:           opts.in,
				Out:          cmd.OutOrStdout(),
				ErrOut:       opts.errOut,
			}, args[0])
		},
	}
}

// newResetCommand пересоздаёт стенд и закрывает активную сессию.
func newResetCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "reset",
		Short: "Пересоздать стенд и закрыть активную сессию",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectReadonly("walrus reset"); err != nil {
				return err
			}
			out := cmd.OutOrStdout()

			if err := runCompose(cmd.Context(), out, "down", "-v"); err != nil {
				return err
			}
			if err := runCompose(cmd.Context(), out, "up", "-d"); err != nil {
				return err
			}

			st, err := store.Open(opts.stateDB)
			if err != nil {
				return err
			}
			defer st.Close()

			active, err := st.GetActiveSession()
			if err != nil {
				return err
			}
			if active == nil {
				fmt.Fprintln(out, "Активной сессии нет.")
				return nil
			}
			if err := st.FinishSession(active.ID, store.StatusReset, active.HintsUsed); err != nil {
				return err
			}
			fmt.Fprintf(out, "Сессия %q закрыта как reset.\n", active.ScenarioID)
			return nil
		},
	}
}

// runCompose - административная операция через os/exec, не через Docker SDK.
func runCompose(ctx context.Context, out io.Writer, args ...string) error {
	full := append([]string{"compose"}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker compose %s: %w", strings.Join(args, " "), err)
	}
	return nil
}
