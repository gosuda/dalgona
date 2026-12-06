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
	}
	for _, c := range cases {
		if err := validateDalgona(t, c.schema, []byte(c.valid)); err != nil {
			t.Errorf("%s rejects the spec shape %s: %v", c.schema, c.valid, err)
		}
		extended := strings.Replace(c.valid, "{", `{"xExtension":7,`, 1)
		if c.valid == "{}" {
			extended = `{"xExtension":7}`
		}
		if err := validateDalgona(t, c.schema, []byte(extended)); err != nil {
			t.Errorf("%s rejects an unknown member in %s: %v", c.schema, extended, err)
		}
		for _, raw := range c.rejects {
			if err := validateDalgona(t, c.schema, []byte(raw)); err == nil {
				t.Errorf("%s accepts %s, want schema rejection", c.schema, raw)
			}
		}
	}
}
