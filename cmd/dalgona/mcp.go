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
	if err := daemon.LoginMCP(ctx, cfg, name, loginPrompt(name, std)); err != nil {
		return err
	}
	return printMCPLogin(std.out, name)
}

func loginPrompt(name string, std stdio) daemon.OAuthPrompt {
	return daemon.OAuthPrompt{
		Open: func(url string) error {
			if _, err := fmt.Fprintf(std.out, "Open this URL to log in to %s:\n%s\nOr paste the redirect URL or code here: ", name, url); err != nil {
				return &commandWriteError{message: "could not write the MCP login instructions", cause: err}
			}
			return nil
		},
		Paste: func(ctx context.Context) (string, error) {
			line, err := bufio.NewReader(std.in).ReadString('\n')
			if line = strings.TrimSpace(line); line != "" {
				return line, nil
			}
			if errors.Is(err, io.EOF) {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "", err
		},
	}
}

func printMCPLogin(out io.Writer, name string) error {
	if _, err := fmt.Fprintf(out, "logged in to MCP server %s\n", name); err != nil {
		return &commandWriteError{message: fmt.Sprintf("logged in to MCP server %s, but could not write the confirmation", name), cause: err}
	}
	return nil
}
