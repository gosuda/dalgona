package rpcserver

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
)

func TestDecisionReplyMapsEveryDecisionForm(t *testing.T) {
	cases := []struct {
		response string
		want     agent.Reply
	}{
		{`{"decision":"accept"}`, agent.ReplyAccept},
		{`{"decision":"approved"}`, agent.ReplyAccept},
		{`{"decision":"acceptForSession"}`, agent.ReplyAcceptSession},
		{`{"decision":"approved_for_session"}`, agent.ReplyAcceptSession},
		{`{"decision":"cancel"}`, agent.ReplyCancel},
		{`{"decision":"abort"}`, agent.ReplyCancel},
		{`{"decision":"decline"}`, agent.ReplyDecline},
		{`{"decision":{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["git"]}}}`, agent.ReplyAccept},
		{`{"decision":{}}`, agent.ReplyAccept},
		{`{"note":"first","decision":"cancel","extra":[1]}`, agent.ReplyCancel},
		{`{"decision":"denied"}`, agent.ReplyDecline},
		{`{"decision":"Accept"}`, agent.ReplyDecline},
		{`{"decision":" accept"}`, agent.ReplyDecline},
		{`{"decision":""}`, agent.ReplyDecline},
		{`{"decision":1}`, agent.ReplyDecline},
		{`{"decision":true}`, agent.ReplyDecline},
		{`{"decision":null}`, agent.ReplyDecline},
		{`{"decision":["accept"]}`, agent.ReplyDecline},
		{`{"Decision":"accept"}`, agent.ReplyDecline},
		{`{}`, agent.ReplyDecline},
		{`null`, agent.ReplyDecline},
		{`"accept"`, agent.ReplyDecline},
		{``, agent.ReplyDecline},
	}
	for _, tc := range cases {
		if got := decisionReply(jsontext.Value(tc.response)); got != tc.want {
			t.Errorf("decision response %s maps to %v, want %v", tc.response, got, tc.want)
		}
	}
}
