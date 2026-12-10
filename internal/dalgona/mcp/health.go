package mcp

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"time"
)

const (
	defaultHealthProbeTimeout = 5 * time.Second
	methodNotFoundCode        = -32601
)

type HealthStatus struct {
	Healthy   bool
	LatencyMs int64
	Error     string
}

func (c *Client) Ping(ctx context.Context) error {
	_, err := c.call(ctx, "ping", jsontext.Value("{}"))
	return err
}

func (c *Client) Health(ctx context.Context) HealthStatus {
	start := time.Now()
	err := c.Ping(ctx)
	elapsed := time.Since(start).Milliseconds()
	if err == nil {
		return HealthStatus{Healthy: true, LatencyMs: elapsed}
	}
	if rpcErr, ok := errors.AsType[*rpcError](err); ok && rpcErr.Code == methodNotFoundCode {
		return HealthStatus{Healthy: true, LatencyMs: elapsed}
	}
	return HealthStatus{Healthy: false, LatencyMs: elapsed, Error: err.Error()}
}

func (c *Client) Reconnect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return io.ErrClosedPipe
	}
	if c.cfg.Command != "" {
		return c.restartStdioLocked(ctx)
	}
	return c.resetHTTPSessionLocked(ctx)
}

func CheckHealth(ctx context.Context, cfg Config) HealthStatus {
	probeCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		probeCtx, cancel = context.WithTimeout(ctx, defaultHealthProbeTimeout)
		defer cancel()
	}
	start := time.Now()
	client, err := New(probeCtx, cfg)
	if err != nil {
		return HealthStatus{
			Healthy:   false,
			LatencyMs: time.Since(start).Milliseconds(),
			Error:     err.Error(),
		}
	}
	status := client.Health(probeCtx)
	_ = client.Close()
	if status.LatencyMs == 0 {
		status.LatencyMs = time.Since(start).Milliseconds()
	}
	return status
}
