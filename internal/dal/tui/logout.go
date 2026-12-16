package tui

import (
	"cmp"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type logoutUpdate struct {
	providerID    string
	isSlotRemoval bool
	slotID        string
	resp          *rpc.AuthLogoutResponse
}

func parseLogoutText(op, text string) (string, string) {
	if op == "logoutSlot" {
		if provider, slot, ok := strings.Cut(text, "\x00"); ok {
			return provider, slot
		}
	}
	return text, ""
}

func (m *model) applyLogout(msg resultMsg) {
	panel := m.login
	isSlotRemoval := msg.op == "logoutSlot"
	if msg.err != nil {
		m.applyLogoutError(panel, msg.err)
		return
	}
	providerID, slotID := parseLogoutText(msg.op, msg.text)
	resp, _ := msg.value.(*rpc.AuthLogoutResponse)
	if panel == nil {
		m.emitLogoutNotice(providerID, isSlotRemoval && resp != nil && resp.SignedIn)
		return
	}
	u := logoutUpdate{
		providerID:    providerID,
		isSlotRemoval: isSlotRemoval,
		slotID:        slotID,
		resp:          resp,
	}
	stillSignedIn, updated, found := applyLogoutToProviders(panel.providers, u)
	stillSignedIn = logoutStillSignedIn(found, stillSignedIn, u)
	m.emitLogoutNotice(providerID, isSlotRemoval && stillSignedIn)
	m.syncLoginAfterLogout(panel, u, stillSignedIn, found, updated)
}

func logoutStillSignedIn(found, stillSignedIn bool, u logoutUpdate) bool {
	if found {
		return stillSignedIn
	}
	return u.isSlotRemoval && u.resp != nil && u.resp.SignedIn
}

func (m *model) applyLogoutError(panel *loginPanel, err error) {
	if panel == nil {
		m.errorf("Sign out failed: %s. Run /login to retry.", loginError(err))
		return
	}
	panel.err = "Sign out failed: " + loginError(err)
}

func (m *model) emitLogoutNotice(providerID string, slotRemovedOnly bool) {
	if slotRemovedOnly {
		m.noticef("Removed slot from %s.", providerID)
		return
	}
	m.noticef("Signed out of %s. Run /login to sign in again", providerID)
}

func (m *model) syncLoginAfterLogout(panel *loginPanel, u logoutUpdate, stillSignedIn, found bool, updated rpc.AuthDescriptor) {
	if panel.phase != loginMethods || panel.provider.Target.ID != u.providerID {
		return
	}
	if !stillSignedIn {
		m.backToProviders()
		return
	}
	if found {
		panel.provider = updated
	} else {
		applyLogoutToDescriptor(&panel.provider, u)
	}
	panel.methods = m.iconSet().loginMethodsFor(panel.provider)
	panel.cursor = min(panel.cursor, max(0, len(panel.methods)-1))
}

func applyLogoutToProviders(providers []rpc.AuthDescriptor, u logoutUpdate) (bool, rpc.AuthDescriptor, bool) {
	var (
		stillSignedIn bool
		updated       rpc.AuthDescriptor
		found         bool
	)
	for i := range providers {
		if providers[i].Target.ID != u.providerID {
			continue
		}
		stillSignedIn = applyLogoutToDescriptor(&providers[i], u)
		updated = providers[i]
		found = true
	}
	return stillSignedIn, updated, found
}

func applyLogoutToDescriptor(d *rpc.AuthDescriptor, u logoutUpdate) bool {
	if u.isSlotRemoval {
		remaining := removeAuthSlot(d.Slots, u.slotID)
		if (u.resp != nil && u.resp.SignedIn) || len(remaining) > 0 {
			d.SignedIn = true
			d.Group = rpc.AuthGroupSignedIn
			d.Slots = remaining
			return true
		}
	}
	d.SignedIn = false
	d.Group = rpc.AuthGroupProviders
	d.Slots = nil
	return false
}

func removeAuthSlot(slots []rpc.AuthSlotSummary, slotID string) []rpc.AuthSlotSummary {
	out := make([]rpc.AuthSlotSummary, 0, len(slots))
	for _, slot := range slots {
		if cmp.Or(slot.ID, slot.Label) == slotID {
			continue
		}
		out = append(out, slot)
	}
	return out
}
