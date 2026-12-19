// Package cli is the command tree of toolbed. A product mounts it
// under its own binary with its own home.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/agentdoc"
	"github.com/trebi-ai/agent-toolbed/harness"
)

// Options configures the command tree.
type Options struct {
	// Name is the command name. Empty is "toolbed".
	Name string
	// Usage is the one-line help. Empty uses a generic text.
	Usage string
	// Home is the default home. --home replaces it.
	Home string
	// Build is the build of this binary.
	Build string
	// Layers are the layer files of a product. The CLI never writes them.
	Layers []toolbed.LayerFile
	// Self is the argv that runs this tree, for example
	// ["/opt/homebrew/bin/toolbed"].
	Self []string
	// ReadOnly refuses each command that writes. The env var
	// TOOLBED_READ_ONLY also sets it.
	ReadOnly bool
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	// Getenv and Getwd default to the os functions. Tests replace them.
	Getenv func(string) string
	Getwd  func() (string, error)
	// HTTPClient downloads the pinned mise. Nil is http.DefaultClient.
	HTTPClient *http.Client
	// Mise is a mise program to use in place of the pinned release.
	Mise string
	// Exec runs a program with argv and gives its exit code. env holds
	// KEY=VALUE entries that replace the same keys of the env of this
	// process. Nil replaces this process on unix, and runs a child on
	// Windows.
	Exec func(path string, argv, env []string) (int, error)
	// harnessTested replaces harness.ClaudeTested and harness.CodexTested in a
	// test.
	harnessTested map[string]bool
	// loginGOOS replaces the system of the login hints in a test.
	loginGOOS string
	// goos, docs and userPath replace runtime.GOOS, the Documents folder
	// and the registry value of the user PATH in a test.
	goos     string
	docs     string
	userPath harness.ValueStore
}

// app holds the options for the actions of one command tree.
type app struct {
	opts Options
}

// usageError is a wrong flag or argument. It gives exit code 2.
type usageError struct{ err error }

// exitError ends a command with a code. The command printed its message.
type exitError struct{ code int }

// Exit codes of Run.
const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2
	// ExitNotFound means that a command is not on this machine and nothing
	// installed it.
	ExitNotFound = toolbed.ExitNotFound
)

// ErrNeedsAnswer means that a command must ask a question, but there is no
// terminal and no --yes. It gives exit code 2.
var ErrNeedsAnswer = toolbed.ErrNeedsAnswer

// Command gives the command tree.
func Command(opts Options) *cli.Command {
	a := &app{opts: opts}
	a.opts.Name = cmp.Or(a.opts.Name, "toolbed")
	a.opts.Usage = cmp.Or(a.opts.Usage, "Keep one ledger of the tools that the agents of this machine use")
	if a.opts.Stdin == nil {
		a.opts.Stdin = os.Stdin
	}
	if a.opts.Stdout == nil {
		a.opts.Stdout = os.Stdout
	}
	if a.opts.Stderr == nil {
		a.opts.Stderr = os.Stderr
	}
	if a.opts.Getenv == nil {
		a.opts.Getenv = os.Getenv
	}
	if a.opts.Getwd == nil {
		a.opts.Getwd = os.Getwd
	}
	if a.opts.Exec == nil {
		a.opts.Exec = execProgram
	}
	root := &cli.Command{
		Name:      a.opts.Name,
		Usage:     a.opts.Usage,
		Writer:    a.opts.Stdout,
		ErrWriter: a.opts.Stderr,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "home", Usage: "the home folder", Value: a.opts.Home},
			&cli.StringFlag{Name: "config", Usage: "the config file (default <home>/toolbed.yaml); the lock is next to it"},
			&cli.BoolFlag{Name: "json", Usage: "print JSON"},
			&cli.BoolFlag{Name: "yes", Usage: "answer yes to each question"},
		},
		Commands: []*cli.Command{
			a.addCommand(), a.removeCommand(), a.lsCommand(), a.whichCommand(), a.lockCommand(), a.syncCommand(),
			a.pinCommand(), a.doctorCommand(), a.setupCommand(), a.uninstallCommand(), a.envCommand(), a.execCommand(),
			a.hookCommand(), a.stateCommand(), a.importCommand(), a.exportCommand(), a.skillsCommand(), a.diffCommand(), a.trustCommand(),
			a.versionCommand(), a.stubCommand(), a.hintCommand(), a.mcpCommand(), a.tokenCommand(), a.loginCommand(),
			a.instructionsCommand(),
		},
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
		Action: func(_ context.Context, cmd *cli.Command) error {
			if cmd.Args().Present() {
				return usageError{fmt.Errorf("unknown command %q; run %s --help", cmd.Args().First(), cmd.Name)}
			}
			return cli.ShowRootCommandHelp(cmd)
		},
	}
	setUsageErrors(root)
	return root
}

// Run runs the tree with args (args[0] is the program) and gives the exit
// code: 0 on success, 1 on an error, 2 on a usage error or on a question
// with no terminal and no --yes. It prints the error on Stderr.
func Run(ctx context.Context, opts Options, args []string) int {
	cmd := Command(opts)
	err := cmd.Run(ctx, args)
	if err == nil {
		return ExitOK
	}
	var ee exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	fmt.Fprintf(cmd.ErrWriter, "%s: %v\n", cmd.Name, err)
	var ue usageError
	if errors.As(err, &ue) || errors.Is(err, ErrNeedsAnswer) {
		return ExitUsage
	}
	if errors.Is(err, toolbed.ErrCommandNotFound) {
		return ExitNotFound
	}
	return ExitError
}

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

func (e exitError) Error() string { return fmt.Sprintf("exit %d", e.code) }

// open opens the bed from the flags, the env and the work folder. needs are
// needs files.
func (a *app) open(ctx context.Context, cmd *cli.Command, dryRun bool, needs ...string) (*toolbed.Bed, error) {
	wd, err := a.opts.Getwd()
	if err != nil {
		return nil, fmt.Errorf("work folder: %w", err)
	}
	return a.openAt(ctx, cmd, wd, dryRun, needs...)
}

// openAt opens the bed with wd as the work folder.
func (a *app) openAt(ctx context.Context, cmd *cli.Command, wd string, dryRun bool, needs ...string) (*toolbed.Bed, error) {
	platform := toolbed.Platform("")
	if a.opts.loginGOOS != "" {
		platform = toolbed.Platform(a.opts.loginGOOS + "-" + runtime.GOARCH)
	} else if a.opts.goos != "" {
		platform = toolbed.Platform(a.opts.goos + "-" + runtime.GOARCH)
	}
	return toolbed.Open(ctx, toolbed.Options{
		Home:       cmd.String("home"),
		Config:     cmd.String("config"),
		Layers:     a.opts.Layers,
		WorkDir:    wd,
		UserHome:   a.userHome(),
		Path:       a.opts.Getenv("PATH"),
		Getenv:     a.opts.Getenv,
		Needs:      slices.DeleteFunc(needs, func(n string) bool { return n == "" }),
		DryRun:     dryRun,
		ReadOnly:   a.readOnly(),
		Name:       a.opts.Name,
		Self:       a.self(cmd),
		Platform:   platform,
		HTTPClient: a.opts.HTTPClient,
		Mise:       a.opts.Mise,
		Asker:      &terminalAsker{in: a.opts.Stdin, out: a.opts.Stderr, yes: cmd.Bool("yes")},
		Build:      a.opts.Build,
		Hooks:      a.hookOptions(cmd, dryRun),
	})
}

// hookOptions gives the options of the hooks from the flags and the
// test fields.
func (a *app) hookOptions(cmd *cli.Command, dry bool) *harness.HookOptions {
	home := toolbed.NewHome(cmd.String("home"))
	var tested map[harness.ID]bool
	if a.opts.harnessTested != nil {
		tested = make(map[harness.ID]bool, len(a.opts.harnessTested))
		for k, v := range a.opts.harnessTested {
			tested[harness.ID(k)] = v
		}
	}
	return &harness.HookOptions{
		UserHome:  a.userHome(),
		Getenv:    a.opts.Getenv,
		GOOS:      a.goos(),
		Self:      a.self(cmd),
		Bin:       home.Bin(),
		Backups:   home.Backups(),
		DryRun:    dry,
		Documents: a.opts.docs,
		UserPath:  a.opts.userPath,
		Tested:    tested,
	}
}

// self is the argv that a stub runs: Self, plus --home and --config when
// the flags change them.
func (a *app) self(cmd *cli.Command) []string {
	if len(a.opts.Self) == 0 {
		return nil
	}
	self := slices.Clone(a.opts.Self)
	if h := cmd.String("home"); h != a.opts.Home {
		self = append(self, "--home", h)
	}
	if c := cmd.String("config"); c != "" {
		self = append(self, "--config", c)
	}
	return self
}

func (a *app) readOnly() bool { return a.opts.ReadOnly || a.opts.Getenv(toolbed.EnvReadOnly) != "" }

// writer refuses a command that writes in the read-only mode.
func (a *app) writer(cmd *cli.Command) error {
	if a.readOnly() && !cmd.Bool("dry-run") {
		return fmt.Errorf("%s: %w", cmd.Name, toolbed.ErrReadOnly)
	}
	return nil
}

func (a *app) out(cmd *cli.Command) printer {
	return printer{w: a.opts.Stdout, json: cmd.Bool("json")}
}

func (a *app) versionCommand() *cli.Command {
	return &cli.Command{
		Name:  "version",
		Usage: "Print the build",
		Action: func(_ context.Context, cmd *cli.Command) error {
			build := cmp.Or(a.opts.Build, "devel")
			p := a.out(cmd)
			if p.json {
				return p.JSON(map[string]string{"build": build})
			}
			return p.Line("%s %s", a.opts.Name, build)
		},
	}
}

func (a *app) skillsCommand() *cli.Command {
	return &cli.Command{
		Name:      "skills",
		Usage:     "Print or write the toolbed skills for agents",
		ArgsUsage: "[NAME | NAME/FILE | --setup DIR | --export DIR | --json]",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "setup", Usage: "write the pointer skills to this folder"},
			&cli.StringFlag{Name: "export", Usage: "write the full skills to this folder"},
		},
		Commands: []*cli.Command{a.skillsLsCommand(), a.skillsScanCommand(), a.skillsUndoCommand()},
		Action: func(_ context.Context, cmd *cli.Command) error {
			return a.skillsDo(cmd)
		},
	}
}

// skillsDo runs one skills command.
func (a *app) skillsDo(cmd *cli.Command) error {
	setupSet, exportSet := cmd.IsSet("setup"), cmd.IsSet("export")
	if err := a.skillsCheck(cmd, setupSet, exportSet); err != nil {
		return err
	}
	p := a.out(cmd)
	switch {
	case setupSet:
		return a.skillsWrite(cmd, p, cmd.String("setup"), true)
	case exportSet:
		return a.skillsWrite(cmd, p, cmd.String("export"), false)
	case cmd.Bool("json"):
		all, err := agentdoc.List()
		if err != nil {
			return err
		}
		return p.JSON(all)
	}
	err := agentdoc.Print(a.opts.Stdout, a.opts.Name, a.opts.Build, cmd.Args().Slice())
	if errors.Is(err, agentdoc.ErrUnknownRef) {
		return usageError{err}
	}
	return err
}

// skillsCheck checks the flags and refs of a skills command.
func (a *app) skillsCheck(cmd *cli.Command, setupSet, exportSet bool) error {
	refs := cmd.Args().Slice()
	if setupSet && exportSet {
		return a.skillsUsage(cmd, "use --setup or --export, not both")
	}
	if cmd.Bool("json") && (setupSet || exportSet) {
		return a.skillsUsage(cmd, "--json does not work with --setup or --export")
	}
	if len(refs) == 0 {
		return nil
	}
	if setupSet {
		return a.skillsUsage(cmd, "--setup takes no refs")
	}
	if exportSet {
		return a.skillsUsage(cmd, "--export takes no refs")
	}
	if cmd.Bool("json") {
		return a.skillsUsage(cmd, "--json takes no refs")
	}
	for _, ref := range refs {
		word, _, _ := strings.Cut(ref, "/")
		if word == "export" {
			return a.skillsUsage(cmd, "use --export <dir>")
		}
		if slices.Contains(agentdoc.Reserved, word) {
			return a.skillsUsage(cmd, "%q is a reserved word", ref)
		}
	}
	return nil
}

// skillsWrite writes the skills to a folder and prints each path.
func (a *app) skillsWrite(cmd *cli.Command, p printer, dir string, setup bool) error {
	name := "--export"
	if setup {
		name = "--setup"
	}
	if dir == "" {
		return a.skillsUsage(cmd, "%s needs a folder", name)
	}
	resolved, err := a.resolvePath(dir)
	if err != nil {
		return err
	}
	var paths []string
	if setup {
		paths, err = agentdoc.Setup(resolved, a.opts.Name)
	} else {
		paths, err = agentdoc.Export(resolved)
	}
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := p.Line("%s", path); err != nil {
			return err
		}
	}
	return nil
}

// skillsUsage gives a usage error that names the skills usage text.
func (a *app) skillsUsage(cmd *cli.Command, format string, args ...any) error {
	return usageError{fmt.Errorf("%s; usage: %s skills %s", fmt.Sprintf(format, args...), a.opts.Name, cmd.ArgsUsage)}
}

// args checks the count of the arguments.
func args(cmd *cli.Command, n int, names string) error {
	if cmd.Args().Len() != n {
		return usageError{fmt.Errorf("%s: want %s", cmd.Name, names)}
	}
	return nil
}

// setUsageErrors marks the flag errors of each command as usage errors.
func setUsageErrors(cmd *cli.Command) {
	cmd.OnUsageError = func(_ context.Context, _ *cli.Command, err error, _ bool) error { return usageError{err} }
	for _, c := range cmd.Commands {
		setUsageErrors(c)
	}
}
