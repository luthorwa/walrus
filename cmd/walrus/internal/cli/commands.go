package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/luthorwa/walrus/internal/desktop"
	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/scenario"
	"github.com/luthorwa/walrus/internal/selfinstall"
	"github.com/luthorwa/walrus/internal/stand"
	"github.com/luthorwa/walrus/internal/store"
	"github.com/luthorwa/walrus/internal/update"
	"github.com/luthorwa/walrus/internal/version"
)

const (
	listHeader   = "ID\tTITLE\tCATEGORY\tDESCRIPTION\tBEST"
	bestTimeDash = "-"
)

// categoryOrder задаёт порядок групп в выводе. Должен совпадать с
// CATEGORY_ORDER в cmd/walrus-web/web/app.js и catalog.js.
var categoryOrder = []string{
	"sql-correctness",
	"ops-incident",
	"connection-pooling",
	"haproxy",
	"dcs",
}

func categoryRank(category string) int {
	if category == "" {
		return len(categoryOrder) + 1
	}
	for i, c := range categoryOrder {
		if c == category {
			return i
		}
	}
	return len(categoryOrder)
}

// sortScenariosByCategory группирует сценарии по категориям, внутри группы
// оставляя порядок по ID. ID не меняются: это стабильный адрес сценария.
func sortScenariosByCategory(scs []*scenario.Scenario) {
	sort.SliceStable(scs, func(i, j int) bool {
		ri, rj := categoryRank(scs[i].Category), categoryRank(scs[j].Category)
		if ri != rj {
			return ri < rj
		}
		if scs[i].Category != scs[j].Category {
			return scs[i].Category < scs[j].Category
		}
		return scs[i].ID < scs[j].ID
	})
}

type rootOptions struct {
	scenariosDir string
	stateDB      string
	projectDir   string
	nodeSpecs    []string
	nodes        map[string]int
	in           io.Reader
	out          io.Writer
	errOut       io.Writer
	stand        *stand.Manager       // тестовая подмена lifecycle-менеджера
	updateClient *update.Client       // тестовая подмена updater'а
	desktop      *desktop.Manager     // тестовая подмена менеджера ярлыка
	installer    *selfinstall.Manager // тестовая подмена self-install
}

func (o *rootOptions) selfInstaller() *selfinstall.Manager {
	if o.installer != nil {
		return o.installer
	}
	return selfinstall.New()
}

func (o *rootOptions) manager(out io.Writer) *stand.Manager {
	if o.stand != nil {
		return o.stand
	}
	return &stand.Manager{
		ProjectDir: o.projectDir,
		StateDB:    o.stateDB,
		Out:        out,
	}
}

// Execute собирает root-команду и запускает её с обработкой SIGINT.
func Execute() error {
	return runCLI(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}

// runCLI - тестируемое ядро Execute: аргументы и потоки передаются явно.
func runCLI(args []string, in io.Reader, out, errOut io.Writer) error {
	opts := &rootOptions{in: in, out: out, errOut: errOut}

	root := &cobra.Command{
		Use:           "walrus",
		Short:         "Тренажёр сценариев отказа для PostgreSQL DBA",
		Version:       version.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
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
	pf.StringVar(&opts.scenariosDir, "scenarios-dir", "", "каталог со сценариями (по умолчанию ищется ./scenarios, затем рядом с бинарником, иначе используются встроенные)")
	pf.StringVar(&opts.stateDB, "state-db", "", "путь к SQLite с состоянием (по умолчанию ~/.walrus/state.db)")
	pf.StringVar(&opts.projectDir, "project-dir", "", "каталог стенда с docker-compose.yml (по умолчанию репозиторий, рядом с бинарником или встроенные ассеты)")
	pf.StringArrayVar(&opts.nodeSpecs, "node", nil, "переопределение узла name=port (можно несколько раз)")

	root.AddCommand(
		newListCommand(opts),
		newRunCommand(opts),
		newConnectCommand(opts),
		newStartCommand(opts),
		newStopCommand(opts),
		newRestartCommand(opts),
		newStatusCommand(opts),
		newResetCommand(opts),
		newLintCommand(opts),
		newVersionCommand(opts),
		newUpdateCommand(opts),
		newDesktopCommand(opts),
		newInstallCommand(opts),
	)

	root.SetArgs(args)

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
			sortScenariosByCategory(scs)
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
				category := sc.Category
				if category == "" {
					category = bestTimeDash
				}
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", sc.ID, sc.Title, category, sc.Description, best)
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
	cmd := &cobra.Command{
		Use:   "run <id|title|random> [грейд] [категория]",
		Short: "Запустить сценарий по id, title или случайный",
		Long: `Запустить сценарий по id, title или случайный.

Для random можно указать грейд и категорию в любом порядке:
  walrus run random
  walrus run random junior
  walrus run random junior Ops
  walrus run random SQL senior
  walrus run random Pooling --unresolved

Категории: OPS, SQL, PGBOUNCER, HAPROXY, DCS. Флаги -r/--resolved и -u/--unresolved
ограничивают random по наличию рекорда: решённые или ещё не решённые.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectReadonly("walrus run"); err != nil {
				return err
			}
			resolved, err := cmd.Flags().GetBool("resolved")
			if err != nil {
				return err
			}
			unresolved, err := cmd.Flags().GetBool("unresolved")
			if err != nil {
				return err
			}
			if resolved && unresolved {
				return fmt.Errorf("--resolved и --unresolved взаимоисключающие")
			}
			var status *bool
			if resolved {
				v := true
				status = &v
			} else if unresolved {
				v := false
				status = &v
			}
			if status != nil && !strings.EqualFold(strings.TrimSpace(args[0]), "random") {
				return fmt.Errorf("флаги --resolved/--unresolved допустимы только с random")
			}
			return runner.Run(cmd.Context(), runner.Options{
				ScenariosDir:   opts.scenariosDir,
				StateDB:        opts.stateDB,
				Nodes:          opts.nodes,
				In:             opts.in,
				Out:            cmd.OutOrStdout(),
				ErrOut:         opts.errOut,
				RandomResolved: status,
			}, args[0], args[1:]...)
		},
	}
	cmd.Flags().BoolP("resolved", "r", false, "только решённые сценарии (есть рекорд)")
	cmd.Flags().BoolP("unresolved", "u", false, "только нерешённые сценарии (рекорда нет)")
	return cmd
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
			if err := opts.manager(out).Reset(cmd.Context()); err != nil {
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
