package hosttest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const marker = "__hosttest"

type step struct {
	run   func(args []string) error
	arity int
}

var steps = map[string]step{
	"print":  {arity: 1, run: func(args []string) error { _, err := fmt.Fprintln(os.Stdout, args[0]); return err }},
	"eprint": {arity: 1, run: func(args []string) error { _, err := fmt.Fprintln(os.Stderr, args[0]); return err }},
	"env":    {arity: 1, run: printEnv},
	"cwd":    {arity: 0, run: printCwd},
	"sleep":  {arity: 1, run: sleep},
	"exit":   {arity: 1, run: exit},
	"append": {arity: 2, run: appendLine},
}

func Dispatch() {
	if len(os.Args) < 2 || os.Args[1] != marker {
		return
	}
	if err := runSteps(os.Args[2:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(125)
	}
	os.Exit(0)
}

func Command(t testing.TB, args ...string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{quote(exe), marker}
	for _, arg := range args {
		parts = append(parts, quote(arg))
	}
	return strings.Join(parts, " ")
}

func Argv(t testing.TB, args ...string) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return append([]string{exe, marker}, args...)
}

func quote(path string) string {
	if runtime.GOOS == "windows" {
		return `"` + path + `"`
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func runSteps(args []string) error {
	for len(args) > 0 {
		next, err := runStep(args)
		if err != nil {
			return err
		}
		args = next
	}
	return nil
}

func runStep(args []string) ([]string, error) {
	s, ok := steps[args[0]]
	if !ok || len(args) <= s.arity {
		return nil, fmt.Errorf("hosttest: bad step %q", args[0])
	}
	return args[1+s.arity:], s.run(args[1 : 1+s.arity])
}

func printEnv(args []string) error {
	value, ok := os.LookupEnv(args[0])
	if !ok {
		value = "unset"
	}
	_, err := fmt.Fprint(os.Stdout, value+"|")
	return err
}

func printCwd([]string) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, dir)
	return err
}

func sleep(args []string) error {
	d, err := time.ParseDuration(args[0])
	if err != nil {
		return err
	}
	time.Sleep(d)
	return nil
}

func exit(args []string) error {
	code, err := strconv.Atoi(args[0])
	if err != nil {
		return err
	}
	os.Exit(code)
	return nil
}

func appendLine(args []string) error {
	if err := os.MkdirAll(filepath.Dir(args[0]), 0o750); err != nil {
		return err
	}
	file, err := os.OpenFile(args[0], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(file, args[1]); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
