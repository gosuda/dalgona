//go:build gui

package composer

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	followUpLimit      = 32
	followUpBytes      = 256 << 10
	shellTextBytes     = 64 << 10
	noticeEmpty        = "Enter a message before sending."
	noticeNoThread     = "Open a thread or start one with /new before sending."
	noticeQueueFull    = "Wait for the active turn to finish: the follow-up queue is full (32 messages or 256 KiB)."
	noticeShellAlt     = "Shell commands run with Enter"
	noticeShellNone    = "Open a thread before running a shell command"
	noticeShellText    = "Enter a command after !."
	noticeShellExclude = "Enter a command after !!."
	noticeShellSize    = "The command exceeds 64 KiB; shorten it."
	noticeShellWait    = "Answer the terminal permission request for the previous command first."
	noticeSpace        = "A command takes no text after its name. Start with // to send a message that begins with /."
	noticeRunUsage     = "Usage: /run <boost|teamwork|swarm|path.star> [prompt]"
)

type submitKind uint8

const (
	submitSend submitKind = iota
	submitSteer
	submitQueue
)

func unknownCommand(query string) string {
	return fmt.Sprintf("No command named /%s. Start with // to send a message that begins with /.", query)
}

func whitespaceOnly(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !unicode.IsSpace(r) }) < 0
}

func sendBlock(env frame) string {
	tv, ok := threadOf(env)
	switch {
	case env.Thread == (state.ThreadKey{}):
		return noticeNoThread
	case !ok:
		return fmt.Sprintf("The thread is still opening on %s; wait for it to load.", env.Thread.Endpoint)
	case tv.Missing:
		return fmt.Sprintf("This thread no longer exists on %s; open another thread.", env.Thread.Endpoint)
	}
	switch tv.Phase {
	case client.PhaseOffline, client.PhaseIncompatible, client.PhaseFailed:
		return fmt.Sprintf("%s is %s; reconnect before sending", env.Thread.Endpoint, tv.Phase)
	case client.PhaseIdle, client.PhaseConnecting, client.PhaseConnected, client.PhaseReconnecting:
	}
	return ""
}

func imagesRefused(env frame, chips []state.Attachment) bool {
	if !hasImages(chips) || env.Thread == (state.ThreadKey{}) {
		return false
	}
	accepts, known := env.view.AcceptsImages(env.Thread)
	return known && !accepts
}

func (d *Dock) submitMessage(env frame, body string, queue bool) {
	if reason := sendBlock(env); reason != "" {
		d.notice.fail(reason)
		return
	}
	kind := submitSend
	switch {
	case queue:
		kind = submitQueue
	case running(env):
		kind = submitSteer
	}
	typed := body
	if whitespaceOnly(body) {
		typed = ""
	}
	if refusal := d.refuseMessage(env, kind, typed); refusal != "" {
		d.notice.fail(refusal)
		return
	}
	d.commit(env, kind, typed)
}

func (d *Dock) refuseMessage(env frame, kind submitKind, typed string) string {
	carried := d.carried(kind)
	switch {
	case typed == "" && len(carried) == 0:
		return noticeEmpty
	case imagesRefused(env, carried):
		return string(errImagesRefused)
	case inputBytes(typed, carried) > inputBudgetBytes:
		return string(errInputBudget)
	case kind == submitQueue && queueFull(env.view.FollowUps(d.key), typed):
		return noticeQueueFull
	}
	return ""
}

func (d *Dock) carried(kind submitKind) []state.Attachment {
	if kind == submitSend {
		return d.draft.chips
	}
	return nil
}

func queueFull(queue []state.FollowUp, typed string) bool {
	used := len(typed)
	for _, f := range queue {
		used += len(f.Text)
		for _, a := range f.Attachments {
			used += len(a.Text)
		}
	}
	return len(queue) >= followUpLimit || used > followUpBytes
}

func (d *Dock) commit(env frame, kind submitKind, typed string) {
	current := d.editor.Draft()
	d.push(env)
	payload := state.Draft{Text: typed, Attachments: slices.Clone(d.carried(kind)), Revision: d.draft.revision}
	switch kind {
	case submitSend:
		env.Submit(state.Send{Key: d.key, Draft: payload})
	case submitSteer:
		env.Submit(state.Steer{Key: d.key, Draft: payload})
	case submitQueue:
		env.Submit(state.Enqueue{Key: d.key, Draft: payload})
	}
	if kind != submitQueue && typed != "" {
		d.sent[env.Thread] = append(d.sent[env.Thread], typed)
	}
	d.pending = pendingSubmit{revision: d.draft.revision, draft: current, chips: slices.Clone(d.draft.chips)}
	if kind == submitSend {
		d.releaseChips()
		d.draft.chips = nil
	}
	if d.setEditor(textinput.Draft{}) == nil {
		d.recall.reset()
		d.notice.clear()
	}
}

func (d *Dock) submitCommand(env frame, e entry) {
	name, args, hasSpace := e.commandParts()
	c, found := lookupCommand(name)
	if hasSpace && !c.acceptsArgs {
		d.notice.fail(noticeSpace)
		return
	}
	if !found {
		d.notice.fail(unknownCommand(name))
		return
	}
	switch c.name {
	case "run":
		d.submitRecipeRun(env, c, args)
	case "sandbox":
		d.runSandboxCommand(env, args)
	default:
		d.openCommand(env, c)
	}
}

func (d *Dock) runSandboxCommand(env frame, arg string) {
	switch arg {
	case "":
		d.clearField(env)
		d.notice.clear()
		env.Open(shell.Route{Panel: "sandbox", Thread: env.Thread})
	case "read-only", "workspace-write", "off":
		target := env.Thread
		if target.Endpoint == "" {
			ep, ok := activeEndpoint(env)
			if !ok {
				d.notice.fail("Open a thread on the intended endpoint, then run /sandbox again")
				return
			}
			target.Endpoint = ep.ID
		}
		d.clearField(env)
		d.notice.clear()
		env.Submit(state.SetThreadSandbox{Thread: target, Mode: arg})
		if env.Announce != nil {
			env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Sandbox set to " + arg + " for this thread"})
		}
	default:
		d.notice.fail("Unknown sandbox mode " + arg + "; use read-only, workspace-write, or off")
	}
}

func (d *Dock) openCommand(env frame, c command) {
	if c.name == "run" {
		if reason := recipeRefusal(env, c); reason != "" {
			d.notice.fail(reason)
			return
		}
		d.primeRunCommand(env)
		return
	}
	if c.name == "exit" && d.editor.Draft().Text != exitText {
		d.notice.fail("Type /exit to close this window.")
		return
	}
	if reason := c.unmet(d.context(env)); reason != "" {
		d.notice.fail(reason)
		return
	}
	d.clearField(env)
	d.notice.clear()
	if c.name == "exit" {
		env.CloseWindow()
		return
	}
	route := shell.Route{Panel: c.name, Thread: env.Thread}
	if c.name == "help" {
		route.Context = "composer"
	}
	env.Open(route)
}

func (d *Dock) primeRunCommand(env frame) {
	const prefix = "/run "
	end := len(prefix)
	if d.setEditor(textinput.Draft{Text: prefix, Selection: textinput.Range{Start: end, End: end}}) == nil {
		d.palette.closed = true
		d.recall.reset()
		d.notice.clear()
		d.push(env)
	}
}

func (d *Dock) submitRecipeRun(env frame, c command, args string) {
	if reason := recipeRefusal(env, c); reason != "" {
		d.notice.fail(reason)
		return
	}
	target, prompt, ok := parseRunArgs(args)
	if !ok {
		d.notice.fail(noticeRunUsage)
		return
	}
	if !validRunTarget(target) {
		d.notice.fail(fmt.Sprintf("Unknown recipe %q. %s", target, noticeRunUsage))
		return
	}
	cwd := ""
	if tv, exists := threadOf(env); exists {
		cwd = tv.Thread.Cwd
	}
	if d.recipeCall != "" {
		env.Submit(state.CancelCall{ID: d.recipeCall})
	}
	id := state.CallID("composer-recipe-" + strconv.FormatUint(d.nextTicket(), 10))
	d.recipeCall = id
	env.Submit(state.RecipeRunCall(id, env.Thread.Endpoint, rpc.RecipeRunParams{
		ThreadID: env.Thread.Thread,
		Target:   target,
		Prompt:   prompt,
		Cwd:      cwd,
	}))
	d.clearField(env)
	d.notice.clear()
}

func recipeRefusal(env frame, c command) string {
	ctx := threadContext{open: env.Thread != (state.ThreadKey{}), running: recipeBusy(env)}
	if reason := c.unmet(ctx); reason != "" {
		return reason
	}
	return sendBlock(env)
}

func recipeBusy(env frame) bool {
	tv, ok := threadOf(env)
	if !ok {
		return false
	}
	if tv.ActiveTurn != "" || tv.Thread.Status.Type == "active" {
		return true
	}
	return slices.ContainsFunc(tv.Requests, func(r state.RequestView) bool { return !r.Answered })
}

func (d *Dock) settleRecipeRun(env frame) {
	if d.recipeCall == "" {
		return
	}
	cv, ok := env.view.Call(d.recipeCall)
	if !ok || cv.State == state.CallRunning || cv.State == state.CallUnknown {
		return
	}
	id := d.recipeCall
	d.recipeCall = ""
	env.Submit(state.CancelCall{ID: id})
	d.finishRecipeCall(env, cv)
}

func (d *Dock) finishRecipeCall(env frame, cv state.CallView) {
	if cv.State == state.CallFailed {
		if cv.Err != nil {
			d.notice.fail(cv.Err.Error())
		}
		return
	}
	res, err := state.DecodeRecipeRunResult(cv.Result)
	if err != nil {
		d.notice.fail(err.Error())
		return
	}
	if env.Announce != nil {
		env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Started recipe " + res.Target})
	}
}

func (d *Dock) runShell(env frame, e entry, alt bool) {
	if refusal := d.refuseShell(env, e, alt); refusal != "" {
		d.notice.fail(refusal)
		return
	}
	d.shell.start(d, env, e.body, e.excludeContext)
}

func (d *Dock) refuseShell(env frame, e entry, alt bool) string {
	tv, ok := threadOf(env)
	switch {
	case alt:
		return noticeShellAlt
	case !ok || tv.Thread.Cwd == "":
		return noticeShellNone
	case whitespaceOnly(e.body):
		if e.excludeContext {
			return noticeShellExclude
		}
		return noticeShellText
	case len(e.body) > shellTextBytes:
		return noticeShellSize
	case d.shell.waiting(d, env):
		return noticeShellWait
	}
	return ""
}
