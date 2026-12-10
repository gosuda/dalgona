package daemon

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"os"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/report"
)

const (
	reportingConfirmation = "yes"
	stageConsent          = "consent"
	stageConfig           = "config"
)

type enableRequest struct {
	method       string
	textHash     string
	confirmation string
}

func reportingExtensions() map[string]rpcserver.Extension {
	return map[string]rpcserver.Extension{rpc.MethodReportingRead: readReporting}
}

func reportingOperations(reloadReporter func()) map[string]rpcserver.Extension {
	var mu sync.Mutex
	serialize := func(change rpcserver.Extension) rpcserver.Extension {
		return func(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
			mu.Lock()
			defer mu.Unlock()
			return change(ctx, params)
		}
	}
	return map[string]rpcserver.Extension{
		rpc.MethodReportingEnable: serialize(func(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
			return enableReporting(params, reloadReporter)
		}),
		rpc.MethodReportingDisable: serialize(func(context.Context, jsontext.Value) (jsontext.Value, error) {
			return disableReporting(reloadReporter)
		}),
	}
}

func LiveReporterOpener(notice io.Writer) func(context.Context, string) (*report.Reporter, error) {
	return func(ctx context.Context, home string) (*report.Reporter, error) {
		cfg, err := config.Load(config.ProductDalgona, "", config.Flags{})
		if err != nil {
			return nil, err
		}
		return report.OpenConsented(ctx, report.OpenParams{
			Home: home, Enabled: cfg.FailureReports.Enabled, Method: cfg.FailureReports.Auth,
			Version: config.Version(), HomeOverridden: os.Getenv("DALGONA_HOME") != "", Notice: notice,
		})
	}
}

func bugBundleSubmitter(home string, homeOverridden bool) func(context.Context, rpcserver.BugSubmitRequest) (string, error) {
	return func(ctx context.Context, req rpcserver.BugSubmitRequest) (string, error) {
		cfg, err := config.LoadWithHome(config.ProductDalgona, home, "", config.Flags{})
		if err != nil {
			return "", err
		}
		return report.SubmitBugBundle(ctx, report.BugBundleSubmitOptions{
			Home:           home,
			Method:         cfg.FailureReports.Auth,
			Version:        config.Version(),
			Submit:         true,
			HomeOverridden: homeOverridden,
			Title:          req.Title,
			Body:           req.Body,
		})
	}
}

func reportingConfig() (config.Config, error) {
	cfg, err := config.Load(config.ProductDalgona, "", config.Flags{})
	if err != nil {
		return config.Config{}, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorUnavailable, Stage: stageConfig})
	}
	return cfg, nil
}

func readReporting(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	cfg, err := reportingConfig()
	if err != nil {
		return nil, err
	}
	method := cfg.FailureReports.Auth
	err = decodeMembers(params, func(name string, d *jsontext.Decoder) error {
		if name != "method" {
			return d.SkipValue()
		}
		value, readErr := rpc.ReadString(d)
		method = value
		return readErr
	})
	if err != nil || !reportingMethod(method) {
		return nil, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	inspection := report.Inspect(cfg.Home, method, time.Now())
	return rpc.Marshal(rpc.ReportingState{
		Method:         method,
		Enabled:        cfg.FailureReports.Enabled && cfg.FailureReports.Auth == method && report.ConsentValid(cfg.Home, method),
		Available:      os.Getenv("DALGONA_HOME") == "" && inspection.Authorization != report.AuthorizationUnavailable,
		ConsentText:    report.ConsentText(method),
		TextHash:       report.ConsentTextHash(method),
		ConsentReceipt: reportingConsentReceipt(inspection.Consent),
		Authorization:  inspection.Authorization,
		Restriction:    reportingRestriction(inspection.Restriction),
		QueueCount:     inspection.QueueCount,
		UncertainCount: inspection.UncertainCount,
	})
}

func enableReporting(params jsontext.Value, reloadReporter func()) (jsontext.Value, error) {
	request, err := decodeEnable(params)
	if err != nil {
		return nil, err
	}
	if request.confirmation != reportingConfirmation {
		return nil, rpc.NativeKind(rpc.ErrorPermissionDenied)
	}
	if current := report.ConsentTextHash(request.method); request.textHash != current {
		return nil, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorStaleRevision, CurrentRevision: current})
	}
	cfg, err := reportingConfig()
	if err != nil {
		return nil, err
	}
	defer reloadReporter()
	if err := report.WriteConsent(cfg.Home, request.method, time.Now()); err != nil {
		return nil, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorUnavailable, Stage: stageConsent})
	}
	edits := []config.SettingEdit{{Key: "failure_reports.auth", Value: request.method}, {Key: "failure_reports.enabled", Value: true}}
	if err := config.WriteSettings(cfg.Home, edits...); err != nil {
		return nil, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorUnavailable, Stage: stageConfig})
	}
	inspection := report.Inspect(cfg.Home, request.method, time.Now())
	return rpc.Marshal(rpc.ReportingEnableResult{
		ConsentReceipt: reportingConsentReceipt(inspection.Consent),
		Authorization:  inspection.Authorization,
	})
}

func decodeEnable(params jsontext.Value) (enableRequest, error) {
	var request enableRequest
	err := decodeMembers(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "method":
			request.method, readErr = rpc.ReadString(d)
		case "textHash":
			request.textHash, readErr = rpc.ReadString(d)
		case "confirmation":
			request.confirmation, readErr = rpc.ReadString(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	if err != nil || !reportingMethod(request.method) || request.textHash == "" || request.confirmation == "" {
		return request, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	return request, nil
}

func disableReporting(reloadReporter func()) (jsontext.Value, error) {
	cfg, err := reportingConfig()
	if err != nil {
		return nil, err
	}
	if err := config.WriteSettings(cfg.Home, config.SettingEdit{Key: "failure_reports.enabled", Value: false}); err != nil {
		return nil, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorUnavailable, Stage: stageConfig})
	}
	reloadReporter()
	if err := report.Disable(cfg.Home); err != nil {
		return nil, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorUnavailable, Stage: stageConsent})
	}
	return rpc.Marshal(rpc.ReportingDisableResult{Enabled: false, QueuedReportsDeleted: true, PublishedIssuesDeleted: false})
}

func reportingMethod(method string) bool { return method == "app" || method == "gh" }

func reportingConsentReceipt(receipt *report.ConsentReceipt) *rpc.ReportingConsentReceipt {
	if receipt == nil {
		return nil
	}
	return &rpc.ReportingConsentReceipt{
		SchemaVersion: receipt.SchemaVersion,
		Time:          rpc.FormatTimestamp(receipt.Time),
		Method:        receipt.Method,
		TextHash:      receipt.TextHash,
	}
}

func reportingRestriction(restriction *report.Restriction) *rpc.ReportingRestriction {
	if restriction == nil {
		return nil
	}
	view := &rpc.ReportingRestriction{Kind: restriction.Kind, Message: restriction.Message}
	if !restriction.Until.IsZero() {
		view.Until = rpc.FormatTimestamp(restriction.Until)
	}
	return view
}
