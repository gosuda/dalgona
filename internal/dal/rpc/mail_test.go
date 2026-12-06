package rpc

import "testing"

func TestMailSchemasHoldTheSpecShapes(t *testing.T) {
	status := MailStatus{RunOnMail: true, Pending: 2, AutoTurns: 4, HeldReason: "Mail held: 4 automatic mail turns reached; send a message to continue"}
	encoded, err := Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"runOnMail":true,"pending":2,"autoTurns":4,"heldReason":"Mail held: 4 automatic mail turns reached; send a message to continue"}`; string(encoded) != want {
		t.Fatalf("encoded = %s, want %s", encoded, want)
	}
	cases := []struct {
		schema  string
		valid   string
		rejects []string
	}{
		{"dalgona.mail.status.params.json", `{"threadId":"t1"}`, []string{`{}`, `{"threadId":""}`, `{"threadId":7}`}},
		{"dalgona.mail.set.params.json", `{"threadId":"t1","runOnMail":true,"operationId":"op-1"}`, []string{
			`{"threadId":"t1"}`, `{"runOnMail":true}`, `{"threadId":"t1","runOnMail":"on"}`,
		}},
		{"dalgona.mail.status.result.json", string(encoded), []string{
			`{"pending":0,"autoTurns":0,"heldReason":""}`,
			`{"runOnMail":false,"pending":-1,"autoTurns":0,"heldReason":""}`,
			`{"runOnMail":false,"pending":0,"autoTurns":5,"heldReason":""}`,
			`{"runOnMail":false,"pending":0,"autoTurns":0}`,
		}},
		{"dalgona.mail.set.result.json", `{"runOnMail":false,"pending":0,"autoTurns":0,"heldReason":""}`, []string{`{}`}},
	}
	for _, c := range cases {
		if err := validateDalgona(t, c.schema, []byte(c.valid)); err != nil {
			t.Errorf("%s rejects the spec shape %s: %v", c.schema, c.valid, err)
		}
		for _, raw := range c.rejects {
			if err := validateDalgona(t, c.schema, []byte(raw)); err == nil {
				t.Errorf("%s accepts %s, want schema rejection", c.schema, raw)
			}
		}
	}
}
