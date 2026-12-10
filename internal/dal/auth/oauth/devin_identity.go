package oauth

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

const (
	devinIdentityTimeout = 30 * time.Second
	devinSessionPrefix   = "devin-session-token$"
)

type DevinIdentity struct {
	Email    string
	Account  string
	OrgID    string
	OrgName  string
	PlanName string
}

func FetchDevinIdentity(ctx context.Context, client *http.Client, endpoint, token string) (DevinIdentity, error) {
	endpoint = cmp.Or(endpoint, devinSeatStatusURL)
	body := encodeDevinStatusRequest(token)
	reqCtx, cancel := context.WithTimeout(ctx, devinIdentityTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return DevinIdentity{}, fmt.Errorf("devin seat status request: %w", err)
	}
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	request.Header.Set("Accept", "*/*")
	response, err := doWith(noRedirectClient(client, devinIdentityTimeout), request)
	if err != nil {
		return DevinIdentity{}, fmt.Errorf("devin seat status: %w", err)
	}
	if statusErr := response.requireSuccess(); statusErr != nil {
		return DevinIdentity{}, fmt.Errorf("devin seat status: %w", statusErr)
	}
	return decodeDevinStatusResponse(response.body)
}

func attachDevinIdentity(ctx context.Context, provider Provider, token Token) Token {
	identity, err := FetchDevinIdentity(ctx, nil, provider.SeatStatusURL, token.Access)
	if err != nil {
		return token
	}
	token.Email = cmp.Or(identity.Email, token.Email)
	token.Account = cmp.Or(identity.Account, token.Account)
	token.OrgID = cmp.Or(identity.OrgID, token.OrgID)
	token.OrgName = cmp.Or(identity.OrgName, token.OrgName)
	return token
}

func encodeDevinStatusRequest(token string) []byte {
	var metadata []byte
	metadata = appendProtoString(metadata, 1, "dalgona")
	metadata = appendProtoString(metadata, 3, devinSessionToken(token))
	metadata = appendProtoString(metadata, 4, "en")
	metadata = appendProtoString(metadata, 5, devinPlatformOS(runtime.GOOS))
	var out []byte
	out = protowire.AppendTag(out, 1, protowire.BytesType)
	return protowire.AppendBytes(out, metadata)
}

func devinSessionToken(token string) string {
	trimmed := strings.TrimSpace(token)
	if strings.HasPrefix(trimmed, devinSessionPrefix) {
		return trimmed
	}
	return devinSessionPrefix + trimmed
}

func devinPlatformOS(goos string) string {
	switch goos {
	case "darwin", "windows":
		return goos
	default:
		return "linux"
	}
}

func appendProtoString(dst []byte, num protowire.Number, value string) []byte {
	if value == "" {
		return dst
	}
	dst = protowire.AppendTag(dst, num, protowire.BytesType)
	return protowire.AppendString(dst, value)
}

func decodeDevinStatusResponse(raw []byte) (DevinIdentity, error) {
	var userRaw, topPlanRaw []byte
	err := walkProtoFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) {
		if typ != protowire.BytesType {
			return
		}
		switch int(num) {
		case 1:
			userRaw = val
		case 2:
			topPlanRaw = val
		}
	})
	if err != nil {
		return DevinIdentity{}, fmt.Errorf("devin seat status decode: %w", err)
	}
	identity, nestedPlanRaw, err := decodeDevinUserStatus(userRaw)
	if err != nil {
		return DevinIdentity{}, err
	}
	planRaw := topPlanRaw
	if len(planRaw) == 0 {
		planRaw = nestedPlanRaw
	}
	return mergeDevinPlanInfo(identity, planRaw)
}

func decodeDevinUserStatus(raw []byte) (DevinIdentity, []byte, error) {
	var identity DevinIdentity
	var teamID string
	var planStatusRaw []byte
	err := walkProtoFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) {
		if typ != protowire.BytesType {
			return
		}
		switch int(num) {
		case 5:
			teamID = strings.TrimSpace(string(val))
		case 7:
			identity.Email = strings.ToLower(strings.TrimSpace(string(val)))
		case 13:
			planStatusRaw = val
		case 36:
			identity.Account = strings.TrimSpace(string(val))
		}
	})
	if err != nil {
		return DevinIdentity{}, nil, fmt.Errorf("devin user status decode: %w", err)
	}
	identity.OrgID = teamID
	nestedPlanRaw, err := extractDevinNestedPlanInfo(planStatusRaw)
	if err != nil {
		return DevinIdentity{}, nil, err
	}
	return identity, nestedPlanRaw, nil
}

func extractDevinNestedPlanInfo(planStatusRaw []byte) ([]byte, error) {
	var planRaw []byte
	err := walkProtoFields(planStatusRaw, func(num protowire.Number, typ protowire.Type, val []byte) {
		if num == 1 && typ == protowire.BytesType {
			planRaw = val
		}
	})
	if err != nil {
		return nil, fmt.Errorf("devin plan status decode: %w", err)
	}
	return planRaw, nil
}

func mergeDevinPlanInfo(identity DevinIdentity, planRaw []byte) (DevinIdentity, error) {
	var devinInfoRaw []byte
	err := walkProtoFields(planRaw, func(num protowire.Number, typ protowire.Type, val []byte) {
		if typ != protowire.BytesType {
			return
		}
		switch int(num) {
		case 2:
			identity.PlanName = strings.TrimSpace(string(val))
		case 33:
			devinInfoRaw = val
		}
	})
	if err != nil {
		return DevinIdentity{}, fmt.Errorf("devin plan info decode: %w", err)
	}
	return mergeDevinOrgInfo(identity, devinInfoRaw)
}

func mergeDevinOrgInfo(identity DevinIdentity, devinInfoRaw []byte) (DevinIdentity, error) {
	err := walkProtoFields(devinInfoRaw, func(num protowire.Number, typ protowire.Type, val []byte) {
		if typ != protowire.BytesType {
			return
		}
		switch int(num) {
		case 4:
			if orgID := strings.TrimSpace(string(val)); orgID != "" {
				identity.OrgID = orgID
			}
		case 8:
			identity.OrgName = strings.TrimSpace(string(val))
		}
	})
	if err != nil {
		return DevinIdentity{}, fmt.Errorf("devin org info decode: %w", err)
	}
	return identity, nil
}

func walkProtoFields(raw []byte, visit func(protowire.Number, protowire.Type, []byte)) error {
	for len(raw) > 0 {
		num, typ, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return protowire.ParseError(tagLen)
		}
		raw = raw[tagLen:]
		if typ == protowire.BytesType {
			val, valLen := protowire.ConsumeBytes(raw)
			if valLen < 0 {
				return protowire.ParseError(valLen)
			}
			visit(num, typ, val)
			raw = raw[valLen:]
			continue
		}
		valLen := protowire.ConsumeFieldValue(num, typ, raw)
		if valLen < 0 {
			return protowire.ParseError(valLen)
		}
		raw = raw[valLen:]
	}
	return nil
}
