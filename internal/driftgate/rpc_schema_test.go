package driftgate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckRPCSchemaBijection(t *testing.T) {
	t.Run("repo tree passes", func(t *testing.T) {
		assertNoFindings(t, CheckRPCSchemaBijection(repoRoot(t)))
	})

	t.Run("duplicate schema directory fails", func(t *testing.T) {
		root := writeMinimalRPCSchemaTree(t)
		dupDir := filepath.Join(root, filepath.FromSlash(rpcServerDupSchemaRel))
		if err := os.MkdirAll(dupDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dupDir, "dalgona.ping.params.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := CheckRPCSchemaBijection(root)
		assertExactSymbols(t, got, []string{"dalgona-schema"})
	})

	t.Run("missing schema fails", func(t *testing.T) {
		root := writeMinimalRPCSchemaTree(t)
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rpcSchemaDirRel), "dalgona.ping.result.json")); err != nil {
			t.Fatal(err)
		}
		got := CheckRPCSchemaBijection(root)
		if len(got) == 0 {
			t.Fatal("expected findings for missing result schema, got none")
		}
		assertExactSymbols(t, got, []string{"dalgona/ping", "dalgona/ping", "dalgona/ping", "dalgona/ping"})
	})

	t.Run("undocumented method fails", func(t *testing.T) {
		root := writeMinimalRPCSchemaTree(t)
		writeFixture(t, root, map[string]string{
			rpcServerPkgDirRel + "/extra.go":                "package rpcserver\nfunc extraMethods() map[string]method {\n\treturn map[string]method{\"dalgona/secret\": nil}\n}\n",
			rpcSchemaDirRel + "/dalgona.secret.params.json": "{}",
			rpcSchemaDirRel + "/dalgona.secret.result.json": "{}",
		})
		got := CheckRPCSchemaBijection(root)
		assertExactSymbols(t, got, []string{"dalgona/secret"})
	})

	t.Run("textparams drift fails", func(t *testing.T) {
		root := writeMinimalRPCSchemaTree(t)
		writeFixture(t, root, map[string]string{
			textParamsRel: "package rpcserver\nvar methodTexts = map[string]textExtractor{\n\t\"dalgona/ping\": directTexts(\"text\"),\n\t\"dalgona/extra\": directTexts(\"name\"),\n}\n",
		})
		got := CheckRPCSchemaBijection(root)
		assertExactSymbols(t, got, []string{"dalgona/extra", "dalgona/extra"})
	})
}

func writeMinimalRPCSchemaTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		rpcPkgDirRel + "/consts.go":                   "package rpc\nconst MethodPing = \"dalgona/ping\"\n",
		rpcServerPkgDirRel + "/server.go":             "package rpcserver\nimport \"github.com/gosuda/dalgona/internal/dal/rpc\"\ntype method func()\nvar methods = map[string]method{\n\trpc.MethodPing: nil,\n}\nfunc emit(s any) { _ = s }\n",
		textParamsRel:                                 "package rpcserver\nvar methodTexts = map[string]textExtractor{\n\t\"dalgona/ping\": directTexts(\"text\"),\n}\n",
		rpcSchemaDirRel + "/dalgona.ping.params.json": "{}",
		rpcSchemaDirRel + "/dalgona.ping.result.json": "{}",
		rpcSchemaDirRel + "/dalgona.pong.json":        "{}",
		protocolSpecRel:                               "# Protocol\n\n|Method|Checked locations|\n|---|---|\n|`dalgona/ping`|`text`|\n\n`dalgona/ping` and `dalgona/pong`\n",
		nativeProtocolSpecRel:                         "# Native Protocol\n",
	})
	return root
}
