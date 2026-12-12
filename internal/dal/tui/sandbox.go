package tui

import (
	"cmp"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func (m *model) sandboxCommand(argument string) tea.Cmd {
	arg := strings.TrimSpace(argument)
	switch arg {
	case "":
		if m.conn.client != nil && m.conn.sandboxCaps == nil {
			return m.call("sandboxInspect", "dalgona/capabilities/read", struct{}{}, new(rpc.Capabilities), "")
		}
		m.commitSandboxInspect()
		return nil
	case "read-only", "workspace-write", "off":
		m.thread.sandbox = arg
		m.thread.sandboxMasked = false
		m.noticef("sandbox set to %s for this thread", arg)
		return nil
	default:
		m.errorf("unknown sandbox mode %q; use read-only, workspace-write, or off", arg)
		return nil
	}
}

func (m *model) adoptSandbox(requested, policy string, effective *rpc.EffectiveSandbox, fallback *rpc.SandboxFallback) {
	m.thread.effectiveSandbox = effective
	m.thread.sandboxFallback = fallback
	mode := serverSandbox(policy, "")
	if effective != nil && effective.Mode != "" {
		mode = effective.Mode
	}
	confined := requested != "" && requested != "off"
	m.thread.sandboxForcedOff = mode == "off" && confined && m.thread.approvalMode != "yolo"
	if mode == "" || mode == "off" {
		mode = requested
	}
	m.thread.sandbox = mode
	m.thread.sandboxMasked = mode == ""
}

func (m *model) applySandboxStatus(value any) tea.Cmd {
	response, ok := value.(*rpc.ThreadReadResponse)
	if !ok {
		return m.unexpectedResult("sandbox status")
	}
	if response.Thread.ID == m.thread.id && m.thread.sandboxMasked && response.EffectiveSandbox != nil {
		m.thread.effectiveSandbox = response.EffectiveSandbox
		m.thread.sandboxMasked = false
	}
	return nil
}

func (m *model) sandboxStatus() string {
	if m.thread.approvalMode == "yolo" || m.thread.sandboxFallback != nil || m.thread.sandboxForcedOff {
		return "off"
	}
	if caps := m.conn.sandboxCaps; caps != nil && !caps.Available {
		return "off"
	}
	if m.thread.sandbox == "" && m.thread.effectiveSandbox != nil {
		return m.thread.effectiveSandbox.Mode
	}
	return cmp.Or(m.thread.sandbox, "off")
}

func (m *model) applyCapabilities(msg resultMsg) {
	caps, ok := msg.value.(*rpc.Capabilities)
	if ok && msg.err == nil && caps != nil {
		m.conn.sandboxCaps = caps.Sandbox
	}
}

func (m *model) outerSandbox() bool {
	if m.conn.sandboxCaps != nil && m.conn.sandboxCaps.OuterSandbox {
		return true
	}
	return m.thread.effectiveSandbox != nil && m.thread.effectiveSandbox.OuterSandbox
}

func (m *model) commitSandboxInspect() {
	m.out.loads++
	m.commit(fmt.Sprintf("sandbox:%d", m.out.loads), m.sandboxInspectLines())
}

func (m *model) sandboxInspectLines() []string {
	mode := m.sandboxStatus()
	network, writable, skipped := sandboxEffectiveDetails(m.thread.effectiveSandbox)
	lines := []string{
		sanitizeText("sandbox mode: " + mode),
		sanitizeText("backend: " + sandboxBackendLine(m.conn.sandboxCaps)),
		sanitizeText("network: " + network),
		sanitizeText("writable roots: " + writable),
		sanitizeText("skipped roots: " + skipped),
		sanitizeText("outer sandbox: " + m.outerSandboxLine()),
	}
	if detail := sandboxFallbackDetail(m.thread.sandboxFallback); detail != "" {
		lines = append(lines, sanitizeText("sandbox fallback: "+detail))
	}
	return lines
}

func sandboxFallbackDetail(fb *rpc.SandboxFallback) string {
	if fb == nil {
		return ""
	}
	cause := strings.TrimSpace(fb.Cause)
	choice := ""
	if fb.Choice != nil {
		choice = strings.TrimSpace(*fb.Choice)
	}
	if cause != "" && choice != "" {
		return cause + " (" + choice + ")"
	}
	return cmp.Or(cause, choice)
}

func sandboxEffectiveDetails(eff *rpc.EffectiveSandbox) (network, writable, skipped string) {
	if eff == nil {
		return "unknown", "none", "none"
	}
	network = cmp.Or(eff.Network, "unknown")
	if eff.NetworkDetail != "" {
		network += " (" + eff.NetworkDetail + ")"
	}
	writable = "none"
	if len(eff.WritableRoots) > 0 {
		writable = strings.Join(eff.WritableRoots, ", ")
	}
	skipped = "none"
	if len(eff.SkippedRoots) > 0 {
		parts := make([]string, 0, len(eff.SkippedRoots))
		for _, root := range eff.SkippedRoots {
			parts = append(parts, root.Path+" ("+root.Reason+")")
		}
		skipped = strings.Join(parts, ", ")
	}
	return network, writable, skipped
}

func sandboxBackendLine(caps *rpc.SandboxCapabilities) string {
	if caps == nil {
		return "unknown"
	}
	backend := cmp.Or(caps.Backend, "unknown")
	if caps.Available {
		return backend + " (available)"
	}
	if caps.UnavailableCause != "" {
		return backend + " (unavailable: " + caps.UnavailableCause + ")"
	}
	return backend + " (unavailable)"
}

func (m *model) outerSandboxLine() string {
	if !m.outerSandbox() {
		return "no"
	}
	if m.conn.sandboxCaps != nil && m.conn.sandboxCaps.OuterSandboxReason != "" {
		return "yes (" + m.conn.sandboxCaps.OuterSandboxReason + ")"
	}
	return "yes"
}
