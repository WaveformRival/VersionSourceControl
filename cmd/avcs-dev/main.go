// Command avcs-dev is the internal developer utility. It is not shipped to users.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"avcs/internal/genproject"
	"avcs/pkg/brand"
)

const usage = `usage: avcs-dev <command>
  version
  md2html --in guide.md --out guide.html
  pack --out a.zip|a.tar.gz [name=]file[*]...   * marks a program
  call <method> [json|-]                call a method of the agent; "-" reads the params from stdin
  gen-project --spec small|large --seed N --out DIR
  mutate --dir DIR --files N [--percent P] [--seed S]
  bench clone --server URL --repo R --dir DIR [--branch main]
  bench commit --ws ID [--mutate N --percent P --seed S]
  bench status --ws ID [--runs 20] [--agent avcs-agent.exe]
  bench sync --ws ID
  bench lock --ws ID [--runs 50]
  soak --server URL --repo R --logins a,b --agent avcs-agent.exe --dir DIR [--clients 10] [--duration 48h] [--files 500] [--pin FP]
       the password of the logins is read from AVCS_DEV_PASSWORD
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], env{in: os.Stdin, out: os.Stdout, errOut: os.Stderr, getenv: os.Getenv})
	stop()
	os.Exit(code)
}

// env is what a command reads and writes; tests replace it.
type env struct {
	in          io.Reader
	out, errOut io.Writer
	getenv      func(string) string
}

// errUsage is a wrong command line: the usage text is shown.
var errUsage = errors.New("wrong command line")

// run executes the command line and returns the process exit code.
func run(ctx context.Context, args []string, e env) int {
	var err error
	switch {
	case len(args) == 1 && (args[0] == "version" || args[0] == "--version"):
		_, err = fmt.Fprintln(e.out, brand.VersionString(brand.DevName))
	case len(args) == 0:
		err = errUsage
	case args[0] == "md2html":
		err = md2htmlCmd(args[1:], e)
	case args[0] == "pack":
		err = packCmd(args[1:])
	case args[0] == "call":
		err = callCmd(ctx, args[1:], e)
	case args[0] == "gen-project":
		err = genCmd(ctx, args[1:], e)
	case args[0] == "mutate":
		err = mutateCmd(ctx, args[1:], e)
	case args[0] == "bench":
		err = benchCmd(ctx, args[1:], e)
	case args[0] == "soak":
		err = soakCmd(ctx, args[1:], e)
	default:
		err = errUsage
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		// Best effort: there is nothing to do if stderr is closed.
		_, _ = fmt.Fprint(e.errOut, usage)
		return 2
	}
	_, _ = fmt.Fprintf(e.errOut, "error: %v\n", err) // the same
	return 1
}

// flags parses the flags of a command; every one of required must be set.
func flags(e env, args []string, define func(*flag.FlagSet), required ...string) error {
	fs := flag.NewFlagSet("avcs-dev", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	define(fs)
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for _, name := range required {
		if !set[name] {
			return errUsage
		}
	}
	return nil
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func genCmd(ctx context.Context, args []string, e env) error {
	var spec, out string
	var seed uint64
	err := flags(e, args, func(fs *flag.FlagSet) {
		fs.StringVar(&spec, "spec", "", "small or large")
		fs.Uint64Var(&seed, "seed", 42, "seed")
		fs.StringVar(&out, "out", "", "empty folder")
	}, "spec", "out")
	if err != nil {
		return err
	}
	s, err := genproject.ByName(spec)
	if err != nil {
		return err
	}
	res, err := genproject.Generate(ctx, out, s, seed)
	if err != nil {
		return err
	}
	return printJSON(e.out, res)
}

func mutateCmd(ctx context.Context, args []string, e env) error {
	var dir string
	o := genproject.MutateOptions{}
	err := flags(e, args, func(fs *flag.FlagSet) {
		fs.StringVar(&dir, "dir", "", "project folder")
		fs.IntVar(&o.Files, "files", 0, "how many files")
		fs.Float64Var(&o.Percent, "percent", 1, "percent of each file")
		fs.Uint64Var(&o.Seed, "seed", 42, "seed")
	}, "dir", "files")
	if err != nil {
		return err
	}
	changed, err := genproject.Mutate(ctx, dir, o)
	if err != nil {
		return err
	}
	return printJSON(e.out, map[string]any{"changed": changed})
}
