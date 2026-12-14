package rpc

const (
	MethodAuthProviders = "dalgona/auth/providers"
	MethodAuthStart     = "dalgona/auth/start"
	MethodAuthSubmit    = "dalgona/auth/submit"
	MethodAuthStatus    = "dalgona/auth/status"
	MethodAuthCancel    = "dalgona/auth/cancel"
	MethodAuthLogout    = "dalgona/auth/logout"
	MethodAuthCompleted = "dalgona/auth/completed"
)

const (
	AuthFlowAPIKey          = "apiKey"
	AuthFlowBrowserCallback = "browserCallback"
	AuthFlowManualCode      = "manualCode"
	AuthFlowDeviceCode      = "deviceCode"
	AuthFlowCursorDeepLink  = "cursorDeepLink"
)

const (
	AuthCallbackLoopback = "backendLoopback"
	AuthCallbackManual   = "manualPaste"
	AuthCallbackDevice   = "device"
)

const (
	AuthKindProvider = "provider"
	AuthKindMCP      = "mcp"
	AuthKindReporter = "reporter"
)

const (
	AuthGroupSignedIn  = "signedIn"
	AuthGroupProviders = "providers"
	AuthGroupRunners   = "runners"
)

const (
	AuthStateAwaitingInput = "awaitingInput"
	AuthStateWaiting       = "waiting"
	AuthStateExchanging    = "exchanging"
	AuthStateSucceeded     = "succeeded"
	AuthStateFailed        = "failed"
	AuthStateCancelled     = "cancelled"
	AuthStateExpired       = "expired"
)

const (
	AuthResponseAPIKey            = "apiKey"
	AuthResponseRedirectURL       = "redirectUrl"
	AuthResponseAuthorizationCode = "authorizationCode"
)

const (
	AuthCancelCancelled = "cancelled"
	AuthCancelCompleted = "completed"
	AuthCancelNotFound  = "notFound"
)

type (
	AuthTarget struct {
		Kind     string `json:"kind"`
		ID       string `json:"id,omitzero"`
		Name     string `json:"name,omitzero"`
		ThreadID string `json:"threadId,omitzero"`
	}
	AuthSlotSummary struct {
		ID     string `json:"id,omitzero"`
		Index  int    `json:"index"`
		Label  string `json:"label"`
		Kind   string `json:"kind,omitzero"`
		Source string `json:"source,omitzero"`
		Status string `json:"status,omitzero"`
		Active bool   `json:"active,omitzero"`
	}
	AuthDescriptor struct {
		Target            AuthTarget        `json:"target"`
		DisplayName       string            `json:"displayName"`
		SignedIn          bool              `json:"signedIn"`
		AccountLabel      string            `json:"accountLabel,omitzero"`
		KeyHint           string            `json:"keyHint,omitzero"`
		Flows             []string          `json:"flows"`
		UnavailableReason string            `json:"unavailableReason,omitzero"`
		Group             string            `json:"group,omitzero"`
		Order             int               `json:"order,omitzero"`
		Aliases           []string          `json:"aliases,omitzero"`
		Slots             []AuthSlotSummary `json:"slots,omitzero"`
	}
	AuthProvidersParams struct {
		ThreadID string `json:"threadId,omitzero"`
	}
	AuthProvidersResponse struct {
		Targets []AuthDescriptor `json:"targets"`
	}
	AuthChallenge struct {
		Kind             string `json:"kind"`
		AuthorizationURL string `json:"authorizationUrl,omitzero"`
		VerificationURL  string `json:"verificationUrl,omitzero"`
		UserCode         string `json:"userCode,omitzero"`
		Prompt           string `json:"prompt,omitzero"`
		ExpiresAt        string `json:"expiresAt"`
	}
	AuthStatus struct {
		TransactionID string         `json:"transactionId"`
		Target        AuthTarget     `json:"target"`
		State         string         `json:"state"`
		Challenge     *AuthChallenge `json:"challenge,omitzero"`
		Error         string         `json:"error,omitzero"`
		ExpiresAt     string         `json:"expiresAt"`
	}
	AuthStartParams struct {
		Target       AuthTarget `json:"target"`
		Flow         string     `json:"flow"`
		CallbackMode string     `json:"callbackMode,omitzero"`
		OperationID  string     `json:"operationId,omitzero"`
	}
	AuthResponse struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	AuthSubmitParams struct {
		TransactionID string       `json:"transactionId"`
		Response      AuthResponse `json:"response"`
		OperationID   string       `json:"operationId,omitzero"`
	}
	AuthTransactionParams struct {
		TransactionID string `json:"transactionId"`
	}
	AuthCancelResponse struct {
		Status string `json:"status"`
	}
	AuthTargetParams struct {
		Target      AuthTarget `json:"target"`
		OperationID string     `json:"operationId,omitzero"`
	}
	AuthLogoutResponse struct {
		SignedIn bool `json:"signedIn"`
	}
	AuthCompletedNotification struct {
		TransactionID string     `json:"transactionId"`
		Target        AuthTarget `json:"target"`
		Provider      string     `json:"provider"`
		State         string     `json:"state"`
		Success       bool       `json:"success"`
		Error         string     `json:"error,omitzero"`
	}
)

func (t AuthTarget) Encode(o *Writer) {
	o.Open()
	o.Str("kind", t.Kind)
	o.OptStr("id", t.ID)
	o.OptStr("name", t.Name)
	o.OptStr("threadId", t.ThreadID)
	o.Close()
}

func (n AuthCompletedNotification) Encode(o *Writer) {
	o.Open()
	o.Str("transactionId", n.TransactionID)
	o.Key("target")
	n.Target.Encode(o)
	o.Str("provider", n.Provider)
	o.Str("state", n.State)
	o.Bool("success", n.Success)
	o.OptStr("error", n.Error)
	o.Close()
}
