package main

import (
	"context"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func evalBatteries(_ context.Context, base app.Base) (app.Batteries, error) {
	modeFn := func() config.ToolMode {
		if base.LiveConfig != nil {
			return base.LiveConfig().ToolMode
		}
		return base.Config.ToolMode
	}
	return app.Batteries{Extension: scripthost.New(scripthost.Config{Judge: base.Judge, Mode: base.Config.ToolMode, ModeFn: modeFn, Eval: base.Config.Eval, Logger: base.Logger})}, nil
}
