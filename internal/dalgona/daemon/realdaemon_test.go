package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
)

const realDaemonEnv = "DALGONA_TEST_REAL_DAEMON"

func runRealDaemon() int {
	home := config.ProductDalgona.Home()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := Run(ctx, home, ownedHost(home), identityServe("test-daemon", os.Getpid(), stop)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func ownedHost(home string) HostFactory {
	return func(ctx context.Context) (*agent.Host, func() error, error) {
		host, closeHost, err := appHost(ctx)
		if err != nil {
			return nil, nil, err
		}
		if err = os.WriteFile(filepath.Join(home, "daemon.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			return nil, nil, errors.Join(err, closeHost())
		}
		return host, closeHost, nil
	}
}
