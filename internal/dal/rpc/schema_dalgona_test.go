package rpc

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func validateDalgona(t *testing.T, path string, raw []byte) error {
	t.Helper()
	sch, err := jsonschema.NewCompiler().Compile(filepath.Join("testdata", "dalgona-schema", path))
	if err != nil {
		t.Fatalf("compile %s: %v", path, err)
	}
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return sch.Validate(value)
}

func TestExtensionSchemasHoldTheSpecShapes(t *testing.T) {
	cases := []struct {
		schema  string
		valid   string
		rejects []string
	}{
		{"dalgona.daemon.identity.params.json", `{}`, []string{`[]`}},
		{
			"dalgona.daemon.identity.result.json",
			`{"build":"0123456789abcdef","pid":4242,"version":"1.2.3","startedAt":"2026-12-06T09:30:00.123456789Z"}`,
			[]string{
				`{"pid":4242,"version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":4242,"startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":4242,"version":"1.2.3"}`,
				`{"build":"0123456789ABCDEF","pid":4242,"version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcde","pid":4242,"version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":"4242","version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":0,"version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":4242,"version":"1.2.3","startedAt":"yesterday"}`,
			},
		},
		{"dalgona.daemon.retire.params.json", `{}`, []string{`null`}},
		{"dalgona.daemon.retire.result.json", `{}`, []string{`"retired"`}},
		{
			"dalgona.script.run.params.json",
			`{"entry":"flows/ship.star","source":"print(1)\n","args":{"k":"v","n":3},"cwd":"/work"}`,
			[]string{
				`{"source":"print(1)\n","cwd":"/work"}`,
				`{"entry":"flows/ship.star","cwd":"/work"}`,
				`{"entry":"flows/ship.star","source":"print(1)\n"}`,
				`{"entry":"","source":"print(1)\n","cwd":"/work"}`,
				`{"entry":"flows/ship.star","source":"print(1)\n","args":["k=v"],"cwd":"/work"}`,
				`{"entry":"flows/ship.star","source":7,"cwd":"/work"}`,
			},
		},
		{
			"dalgona.script.run.result.json",
			`{"exitCode":1,"output":"step one\nworkflow failed: boom (invalid_args at args)\n"}`,
			[]string{
				`{"output":"3\n"}`,
				`{"exitCode":0}`,
				`{"exitCode":2,"output":"3\n"}`,
				`{"exitCode":"0","output":"3\n"}`,
				`{"exitCode":0,"output":["3"]}`,
			},
		},
		{
			"dalgona.daltoki.draft.edit.params.json",
			`{"draftId":"d1","expectedRevision":"r1","title":"Fix the parser","body":"line one\nline two","operationId":"op-1"}`,
			[]string{
				`{"expectedRevision":"r1","body":"text","operationId":"op-1"}`,
				`{"draftId":"d1","body":"text","operationId":"op-1"}`,
				`{"draftId":"d1","expectedRevision":"r1","operationId":"op-1"}`,
				`{"draftId":"d1","expectedRevision":"r1","body":"text"}`,
				`{"draftId":"d1","expectedRevision":"r1","body":"","operationId":"op-1"}`,
				`{"draftId":"d1","expectedRevision":"r1","title":7,"body":"text","operationId":"op-1"}`,
			},
		},
		{
			"dalgona.daltoki.draft.edit.result.json",
			`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending","revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
			[]string{
				`{"jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending","revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"open","revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":"17","title":"","body":"text","state":"pending","revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending","revision":"r1"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending","url":7,"revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
			},
		},
		{
			"dalgona.auth.providers.params.json",
			`{"threadId":"t1"}`,
			[]string{`{"threadId":7}`, `[]`},
		},
		{
			"dalgona.auth.providers.result.json",
			`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"group":"providers","order":2,"aliases":["gpt"],"slots":[{"index":0,"label":"api-key-1","kind":"api_key","source":"stored","status":"available","active":true}]}]}`,
			[]string{
				`{}`,
				`{"targets":[{"target":{"kind":"provider"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"]}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["magicLink"]}]}`,
				`{"targets":[{"target":{"kind":"reporter","id":"other"},"displayName":"Reporter","signedIn":false,"flows":[]}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"group":"unknown"}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"order":-1}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"aliases":[""]}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"slots":[{"index":0}]}]}`,
			},
		},
		{
			"dalgona.auth.start.params.json",
			`{"target":{"kind":"provider","id":"chatgpt"},"flow":"deviceCode","callbackMode":"device","operationId":"op-1"}`,
			[]string{
				`{"target":{"kind":"provider","id":"openai"},"flow":"apiKey","callbackMode":"manualPaste","operationId":"op-1"}`,
				`{"target":{"kind":"provider","id":"chatgpt"},"flow":"deviceCode","operationId":"op-1"}`,
				`{"target":{"kind":"provider","id":"chatgpt"},"flow":"deviceCode","callbackMode":"backendLoopback","operationId":"op-1"}`,
				`{"target":{"kind":"provider","id":"chatgpt"},"flow":"deviceCode","callbackMode":"device"}`,
				`{"target":{"kind":"mcp"},"flow":"manualCode","callbackMode":"manualPaste","operationId":"op-1"}`,
			},
		},
		{
			"dalgona.auth.start.result.json",
			`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"awaitingInput","challenge":{"kind":"apiKey","prompt":"Paste the OpenAI API key","expiresAt":"2026-12-06T09:32:00.000Z"},"expiresAt":"2026-12-06T09:32:00.000Z"}`,
			[]string{
				`{"target":{"kind":"provider","id":"openai"},"state":"awaitingInput","expiresAt":"2026-12-06T09:32:00.000Z"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"running","expiresAt":"2026-12-06T09:32:00.000Z"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"awaitingInput","expiresAt":"soon"}`,
			},
		},
		{
			"dalgona.auth.submit.params.json",
			`{"transactionId":"auth-1","response":{"kind":"apiKey","value":"sk-test"},"operationId":"op-1"}`,
			[]string{
				`{"transactionId":"auth-1","response":{"kind":"apiKey","value":""},"operationId":"op-1"}`,
				`{"transactionId":"auth-1","response":{"kind":"other","value":"sk-test"},"operationId":"op-1"}`,
				`{"transactionId":"auth-1","response":{"kind":"apiKey","value":"sk-test"}}`,
			},
		},
		{
			"dalgona.auth.submit.result.json",
			`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"succeeded","expiresAt":"2026-12-06T09:32:00.000Z"}`,
			[]string{
				`{"transactionId":"","target":{"kind":"provider","id":"openai"},"state":"succeeded","expiresAt":"2026-12-06T09:32:00.000Z"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"succeeded","error":7,"expiresAt":"2026-12-06T09:32:00.000Z"}`,
			},
		},
		{
			"dalgona.auth.status.params.json",
			`{"transactionId":"auth-1"}`,
			[]string{`{}`, `{"transactionId":""}`},
		},
		{
			"dalgona.auth.status.result.json",
			`{"transactionId":"auth-1","target":{"kind":"provider","id":"chatgpt"},"state":"waiting","challenge":{"kind":"deviceCode","verificationUrl":"https://auth.example/verify","userCode":"WXYZ-1234","expiresAt":"2026-12-06T09:45:00.000Z"},"expiresAt":"2026-12-06T09:46:00.000Z"}`,
			[]string{
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"chatgpt"},"state":"waiting"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"chatgpt"},"state":"waiting","challenge":{"kind":"deviceCode"},"expiresAt":"2026-12-06T09:46:00.000Z"}`,
			},
		},
		{
			"dalgona.auth.cancel.params.json",
			`{"transactionId":"auth-1"}`,
			[]string{`{}`, `{"transactionId":""}`},
		},
		{
			"dalgona.auth.cancel.result.json",
			`{"status":"cancelled"}`,
			[]string{`{}`, `{"status":"canceled"}`, `{"status":1}`},
		},
		{
			"dalgona.auth.logout.params.json",
			`{"target":{"kind":"provider","id":"openai"},"operationId":"op-1"}`,
			[]string{
				`{"target":{"kind":"provider","id":"openai"}}`,
				`{"target":{"kind":"provider"},"operationId":"op-1"}`,
			},
		},
		{
			"dalgona.auth.logout.result.json",
			`{"signedIn":false}`,
			[]string{`{}`, `{"signedIn":"false"}`},
		},
		{
			"dalgona.auth.logout.result.json",
			`{"signedIn":true}`,
			[]string{`{}`, `{"signedIn":"false"}`},
		},
		{
			"dalgona.auth.completed.json",
			`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"succeeded","success":true}`,
			[]string{
				`{"target":{"kind":"provider","id":"openai"},"provider":"openai","state":"succeeded","success":true}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"waiting","success":false}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"provider":"","state":"failed","success":false,"error":"bad key"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"failed","success":"no"}`,
			},
		},
	}
	for _, c := range cases {
		assertSchemaSpecCase(t, c.schema, c.valid, c.rejects)
	}
}

func assertSchemaSpecCase(t *testing.T, schema, valid string, rejects []string) {
	t.Helper()
	if err := validateDalgona(t, schema, []byte(valid)); err != nil {
		t.Errorf("%s rejects the spec shape %s: %v", schema, valid, err)
	}
	extended := strings.Replace(valid, "{", `{"xExtension":7,`, 1)
	if valid == "{}" {
		extended = `{"xExtension":7}`
	}
	if err := validateDalgona(t, schema, []byte(extended)); err != nil {
		t.Errorf("%s rejects an unknown member in %s: %v", schema, extended, err)
	}
	for _, raw := range rejects {
		if err := validateDalgona(t, schema, []byte(raw)); err == nil {
			t.Errorf("%s accepts %s, want schema rejection", schema, raw)
		}
	}
}

func TestWave2ContractSchemasHoldTheSpecShapes(t *testing.T) {
	cases := []struct {
		schema  string
		valid   string
		rejects []string
	}{
		{
			"dalgona.usage.read.result.json",
			`{"reservePct":10,"totalCostUsd":"1.0000","threadCostUsd":"0.2500","models":[],"quotas":[{"provider":"chatgpt","kind":"windows","status":"ok","usedPct":25,"windows":[{"label":"5h","usedPct":25,"hasUsedPct":true}]},{"provider":"openrouter","kind":"balance","status":"ok","usedPct":0,"balance":{"amount":12.5,"currency":"USD"}},{"provider":"qwen","kind":"localOnly","status":"localOnly","usedPct":0},{"provider":"deepseek","kind":"unavailable","status":"unavailable","usedPct":0}]}`,
			[]string{
				`{"reservePct":10,"totalCostUsd":"1.0000","threadCostUsd":"0.2500","models":[],"quotas":[{"provider":"chatgpt","kind":"bogus","status":"ok","usedPct":0}]}`,
				`{"reservePct":10,"totalCostUsd":"1.0000","threadCostUsd":"0.2500","models":[],"quotas":[{"provider":"chatgpt","kind":"windows","status":"ok","usedPct":0,"windows":[{"usedPct":10}]}]}`,
				`{"reservePct":10,"totalCostUsd":"1.0000","threadCostUsd":"0.2500","models":[],"quotas":[{"provider":"openrouter","kind":"balance","status":"ok","usedPct":0,"balance":{"currency":"USD"}}]}`,
			},
		},
		{
			"dalgona.preset.set.params.json",
			`{"threadId":"t1","name":"Deep","scope":"thread"}`,
			[]string{
				`{}`,
				`{"name":""}`,
				`{"threadId":"t1","name":"Deep","scope":"workspace"}`,
				`{"threadId":"t1","name":"Deep","reset":true}`,
				`{"threadId":"t1","reset":false}`,
			},
		},
		{
			"dalgona.preset.list.result.json",
			`{"active":"Balanced","presets":[{"name":"Balanced","default":"a/m1","slow":"a/m2","smol":"a/m3","advisor":"a/m2","active":true,"builtin":true}],"scope":"thread","globalActive":"Balanced","presetInherited":true,"advisor":"a/m2","roles":{"advisor":{"role":"advisor","model":"a/m2","effort":"medium","inherited":true,"scope":"global"}}}`,
			[]string{
				`{"active":"Balanced","presets":[],"scope":"workspace"}`,
				`{"active":"Balanced","presets":[],"roles":{"bogus":{"role":"bogus","inherited":true}}}`,
				`{"active":"Balanced","presets":[],"roles":{"advisor":{"role":"advisor"}}}`,
			},
		},
		{
			"dalgona.role.set.params.json",
			`{"threadId":"t1","scope":"thread","role":"advisor","model":"anthropic/claude-fable-5-1","effort":"high"}`,
			[]string{
				`{}`,
				`{"role":"advisor"}`,
				`{"role":"unknown","model":"anthropic/claude-fable-5-1"}`,
				`{"role":"advisor","effort":"ultra"}`,
				`{"role":"advisor","model":"anthropic/claude-fable-5-1","reset":true}`,
				`{"role":"advisor","effort":"low","reset":true}`,
				`{"role":"advisor","model":"anthropic/claude-fable-5-1","scope":"workspace"}`,
			},
		},
		{
			"dalgona.role.set.result.json",
			`{"scope":"thread","threadId":"t1","role":"advisor","model":"anthropic/claude-fable-5-1","effort":"medium","inherited":true,"active":"Balanced"}`,
			[]string{
				`{}`,
				`{"scope":"workspace","role":"advisor","inherited":true}`,
				`{"scope":"thread","role":"unknown","inherited":true}`,
				`{"scope":"thread","role":"advisor","effort":"ultra","inherited":false}`,
			},
		},
		{
			"dalgona.topology.updated.json",
			`{"threadId":"t1","recipe":"swarm","activeCount":1,"doneCount":0,"failedCount":0,"d2Source":"a -> b","nodes":[{"id":"w1","label":"worker","state":"running"}],"edges":[{"from":"root","to":"w1","kind":"spawn"}]}`,
			[]string{
				`{"threadId":"t1","topology":{"activeCount":1,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[],"edges":[]}}`,
				`{"activeCount":0,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[],"edges":[]}`,
				`{"threadId":"","activeCount":0,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[],"edges":[]}`,
			},
		},
		{
			"dalgona.recipe.run.params.json",
			`{"threadId":"t1","target":"boost","prompt":"check contracts","args":{"workers":2},"cwd":"/work","operationId":"op-1"}`,
			[]string{
				`{}`,
				`{"target":""}`,
				`{"target":"boost","args":["workers=2"]}`,
				`{"target":"boost","operationId":""}`,
			},
		},
		{
			"dalgona.recipe.run.result.json",
			`{"runId":"run-1","threadId":"t1","target":"boost","status":"started"}`,
			[]string{
				`{}`,
				`{"runId":"","threadId":"t1","target":"boost","status":"started"}`,
				`{"runId":"run-1","threadId":"t1","target":"boost","status":"queued"}`,
			},
		},
	}
	for _, c := range cases {
		assertSchemaSpecCase(t, c.schema, c.valid, c.rejects)
	}
}
