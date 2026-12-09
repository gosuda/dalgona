package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dalgona/daemon"
)

func runMCP(ctx context.Context, args []string, std stdio) int {
	if len(args) != 2 || args[0] != "login" {
		return usage(std, "mcp login <name>")
	}
	cfg, err := loadConfig()
	if err != nil {
		return fail(std, 1, err)
	}
	if err := mcpLogin(ctx, cfg, args[1], std); err != nil {
		return fail(std, 1, err)
	}
	return 0
}

func mcpLogin(ctx context.Context, cfg config.Config, name string, std stdio) error {
	prompt := daemon.OAuthPrompt{
		Open: func(url string) error {
			_, writeErr := fmt.Fprintf(std.out, "Open this URL to log in to %s:\n%s\n", name, url)
			return writeErr
		},
		Paste: pasteCode(ctx, bufio.NewReader(std.in), std.out),
	}
	if err := daemon.LoginMCP(ctx, cfg, name, prompt); err != nil {
		return err
	}
	fmt.Fprintf(std.out, "logged in to MCP server %s\n", name)
	return nil
}

func pasteCode(_ context.Context, lines *bufio.Reader, out io.Writer) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		fmt.Fprint(out, "Or paste the redirect URL or code here: ")
		line, err := lines.ReadString('\n')
		if line = strings.TrimSpace(line); line != "" {
			return line, nil
		}
		if errors.Is(err, io.EOF) {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "", err
	}
}
