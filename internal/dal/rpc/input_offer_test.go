package rpc

import (
	"encoding/json/jsontext"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestInputOfferPreservesReplayAndExplicitDefaults(t *testing.T) {
	raw, err := os.ReadFile("../tool/ask/testdata/transitions/client-batch.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecodeInputOffer(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Structured() || len(p.Questions) != 3 || p.ExpiresAt-p.ServerTime != 252000 {
		t.Fatal("lost batch or elapsed host time during replay")
	}
	choice, number, multi := p.Questions[0], p.Questions[1], p.Questions[2]
	checkChoiceOffer(t, choice, multi)
	checkNumberOffer(t, number)
}

func checkChoiceOffer(t *testing.T, choice, multi ToolRequestUserInputQuestion) {
	t.Helper()
	if choice.Context != "Choose where to keep this draft." {
		t.Error("lost choice context")
	}
	if !slices.Equal(choice.Default.Picks, []string{"o2"}) || choice.Options[1].ID != "o2" || choice.Options[1].Preview != "drafts/current.txt" {
		t.Error("choice recommendation or its preview changed")
	}
	if !multi.MultiSelect || !multi.IsOther || len(multi.Default.Picks) != 0 {
		t.Error("unmarked multiple choice must stay unanswered and allow Other")
	}
}

func checkNumberOffer(t *testing.T, q ToolRequestUserInputQuestion) {
	t.Helper()
	if q.Input != "number" || q.Options != nil || q.Placeholder != "Days" || q.Default.Text != "7" {
		t.Error("numeric editor or its recommendation changed")
	}
	if q.Min == nil || q.Max == nil || *q.Min != 1 || *q.Max != 30 {
		t.Error("lost inclusive bounds")
	}
}

func TestInputOfferKeepsHostRequestsUntimed(t *testing.T) {
	for _, raw := range []string{
		`{"questions":[]}`,
		`{"questions":[{"id":"name","question":"Name?","options":null}]}`,
		`{"questions":[{"id":"secret","isSecret":true,"options":[]}]}`,
	} {
		p, err := DecodeInputOffer(jsontext.Value(raw))
		if err != nil || p.Structured() {
			t.Fatalf("sparse legacy request no longer accepted as basic: %v", err)
		}
	}
}

func TestInputOfferPreservesLegacySandboxAuthority(t *testing.T) {
	raw := jsontext.Value(`{"threadId":"t1","autoResolutionMs":null,"questions":[{"id":"grant","kind":"sandbox_root_grant","header":"","question":"Allow?","options":[{"id":"deny","label":"No"},{"id":"grant_once","label":"Once"}]}]}`)
	p, err := DecodeInputOffer(raw)
	if err != nil || p.Structured() || len(p.Questions) != 1 {
		t.Fatalf("sandbox grant changed protocol: %v", err)
	}
	q := p.Questions[0]
	if q.ID != "grant" || q.Kind != "sandbox_root_grant" || q.Options[0].ID != "deny" || q.Default != nil {
		t.Error("lost sandbox routing or invented a default")
	}
}

const inputEnvelope = `{"threadId":"t","turnId":"u","itemId":"i","isBlocking":true,"expiresAt":401000,"serverTime":101000,"questions":[`

const inputBoolean = `{"id":"q1","header":"Keep","question":"Keep it?","input":"boolean","isOther":false,"isSecret":false,"multiSelect":false,"options":[{"id":"o1","label":"Yes","description":"Keep"},{"id":"o2","label":"No","description":"Discard"}],"default":{}}`

const inputRange = `{"id":"q1","header":"Rate","question":"How much?","input":"range","isOther":false,"isSecret":false,"multiSelect":false,"options":null,"min":-1,"max":0,"default":{"text":"-1.0"}}`

func TestInputOfferDistinguishesFalseFromUnanswered(t *testing.T) {
	second := strings.NewReplacer(`"q1"`, `"q2"`, `Keep it?`, `Keep both?`, `"default":{}`, `"default":{"picks":["o2"],"future":null}`).Replace(inputBoolean)
	raw := inputEnvelope + inputBoolean + "," + second + `],"future":{"a":[true]}}`
	raw = strings.Replace(raw, `"serverTime":101000`, `"serverTime":401001`, 1)
	p, err := DecodeInputOffer(jsontext.Value(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Structured() || p.ServerTime <= p.ExpiresAt || len(p.Questions) != 2 {
		t.Fatal("late offer lost before host resolution")
	}
	if len(p.Questions[0].Default.Picks) != 0 || !slices.Equal(p.Questions[1].Default.Picks, []string{"o2"}) {
		t.Error("an unmarked boolean and explicit false are distinct")
	}
}

func TestInputOfferRejectsMalformedBatchesWithoutDowngrade(t *testing.T) {
	base := inputEnvelope + inputBoolean + `]}`
	for _, pair := range [][2]string{
		{`"serverTime":101000,`, ``},
		{`"expiresAt":401000,`, ``},
		{`"expiresAt":401000,"serverTime":101000,`, ``},
		{`101000`, `0`},
		{`101000`, `null`},
		{`101000`, `-1`},
		{`101000`, `1.5`},
		{`401000`, `401001`},
		{`401000`, `9223372036854775808`},
		{`"isBlocking":true`, `"isBlocking":false`},
		{`"threadId":"t"`, `"threadId":""`},
		{`"questions":[` + inputBoolean + `]`, `"questions":[]`},
		{`"q1"`, `"q2"`},
		{`"o2"`, `"o1"`},
		{`"o2"`, `"o3"`},
		{`"input":"boolean"`, `"input":"email"`},
		{`"input":"boolean"`, `"input":""`},
		{`"isOther":false`, `"isOther":true`},
		{`"multiSelect":false`, `"multiSelect":null`},
		{`"isSecret":false`, `"kind":"sandbox_choice","isSecret":false`},
		{`"isSecret":false,`, ``},
		{`"default":{}`, `"default":null`},
		{`"default":{}`, `"default":{},"default":{}`},
		{`"default":{}`, `"default":{"picks":null}`},
		{`"default":{}`, `"default":{"picks":[]}`},
		{`"default":{}`, `"default":{"picks":["o1","o2","o3","o4","o5","o6","o7"]}`},
		{`"default":{}`, `"default":{"picks":["o3"]}`},
		{`"default":{}`, `"default":{"picks":["o1","o2"]}`},
		{`"default":{}`, `"default":{"text":"No"}`},
		{`"default":{}`, `"default":{"text":"yes","picks":["o1"]}`},
		{`,"default":{}`, ``},
		{`"default":{}`, `"future":{}`},
		{`"label":"Yes"`, `"label":"NO"`},
		{`"label":"Yes"`, `"label":"Other"`},
		{`"label":"Yes"`, `"label":"\ud800"`},
		{`"label":"Yes"`, `"label":"A\u0000B"`},
		{`]}`, `,{"id":"q2","question":"Legacy"}]}`},
		{`]}`, `,` + strings.Replace(inputRange, `"q1"`, `"q2"`, 1) + `]}`},
		{`]}`, `]} {}`},
		{`]}`, `]} !`},
	} {
		rejectOfferChange(t, base, pair)
	}
	for _, raw := range []string{`{"questions":[{"id":"q1","input":"text"}]}`, `{"questions":[{"id":"q1","default":{}}]}`, `{"questions":[null]}`, `{"questions":null}`} {
		if _, err := DecodeInputOffer(jsontext.Value(raw)); err == nil {
			t.Error("malformed question became a legacy request")
		}
	}
}

func rejectOfferChange(t *testing.T, base string, pair [2]string) {
	t.Helper()
	raw := strings.Replace(base, pair[0], pair[1], 1)
	if raw == base {
		t.Fatal("invalid negative control")
	}
	p, err := DecodeInputOffer(jsontext.Value(raw))
	if err == nil || len(p.Questions) != 0 {
		t.Errorf("returned a usable offer for invalid replacement %q", pair[1])
	}
}

func TestInputOfferChecksEditorBoundsWithoutRewritingNumbers(t *testing.T) {
	base := inputEnvelope + inputRange + `]}`
	p, err := DecodeInputOffer(jsontext.Value(base))
	if err != nil || !p.Structured() || p.Questions[0].Default.Text != "-1.0" {
		t.Fatalf("range recommendation at lower bound lost its spelling: %v", err)
	}
	date := strings.NewReplacer(`"range"`, `"date"`, `"min":-1,"max":0,`, ``, `"-1.0"`, `"2024-02-29"`).Replace(base)
	p, err = DecodeInputOffer(jsontext.Value(date))
	if err != nil || !p.Structured() || p.Questions[0].Default.Text != "2024-02-29" {
		t.Fatalf("valid leap-day recommendation lost its spelling: %v", err)
	}
	rejectOfferChange(t, date, [2]string{"2024-02-29", "2023-02-29"})
	for _, pair := range [][2]string{
		{`"min":-1,`, ``},
		{`"max":0`, `"max":-1`},
		{`"min":-1`, `"min":-1e999`},
		{`"range"`, `"date"`},
		{`"range"`, `"unknown"`},
		{`"-1.0"`, `"01"`},
		{`"-1.0"`, `"1"`},
		{`"-1.0"`, `"-1e999"`},
		{`"text":"-1.0"`, `"picks":["o1"]`},
	} {
		rejectOfferChange(t, base, pair)
	}
}
