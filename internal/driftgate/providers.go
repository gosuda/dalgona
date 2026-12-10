package driftgate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	checkProviders   = "provider-bijection"
	authProvidersRel = "internal/dal/auth/providers.go"
	providersSpecRel = "docs/dal/spec/providers.md"
	oauthSpecRel     = "docs/dal/spec/oauth.md"
)

type providerSets struct {
	all   []string
	oauth []string
}

func CheckProviderBijection(root string) []Finding {
	sets, findings := parseAuthProviders(root)
	if len(findings) > 0 {
		return findings
	}
	providersDoc, err := readRepoFile(root, providersSpecRel)
	if err != nil {
		return []Finding{missingFileFinding(checkProviders, providersSpecRel, err)}
	}
	oauthDoc, err := readRepoFile(root, oauthSpecRel)
	if err != nil {
		return []Finding{missingFileFinding(checkProviders, oauthSpecRel, err)}
	}
	var out []Finding
	for _, id := range sets.all {
		if !docMentionsID(providersDoc, id) {
			out = append(out, Finding{
				Check:  checkProviders,
				File:   providersSpecRel,
				Symbol: id,
				Want:   "provider specification coverage",
				Got:    "missing",
			})
		}
	}
	for _, id := range sets.oauth {
		if !docMentionsID(oauthDoc, id) {
			out = append(out, Finding{
				Check:  checkProviders,
				File:   oauthSpecRel,
				Symbol: id,
				Want:   "OAuth specification coverage",
				Got:    "missing",
			})
		}
	}
	sortFindings(out)
	return out
}

func parseAuthProviders(root string) (providerSets, []Finding) {
	path := filepath.Join(root, filepath.FromSlash(authProvidersRel))
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return providerSets{}, []Finding{missingFileFinding(checkProviders, authProvidersRel, err)}
	}
	apiKeys := extractReturnedStringSlice(file, "APIKeyProviders")
	oauth := extractReturnedStringSlice(file, "OAuthProviders")
	if len(apiKeys) == 0 && len(oauth) == 0 {
		return providerSets{}, []Finding{{
			Check:  checkProviders,
			File:   authProvidersRel,
			Symbol: "Providers",
			Want:   "APIKeyProviders and OAuthProviders",
			Got:    "none",
		}}
	}
	all := mergeUniqueStrings(apiKeys, oauth)
	slices.Sort(oauth)
	return providerSets{all: all, oauth: oauth}, nil
}

func extractReturnedStringSlice(file *ast.File, funcName string) []string {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != funcName || fn.Body == nil {
			continue
		}
		if vals := extractReturnSliceStrings(fn.Body); vals != nil {
			return vals
		}
	}
	return nil
}

func extractReturnSliceStrings(body *ast.BlockStmt) []string {
	for _, stmt := range body.List {
		ret, ok := stmt.(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			continue
		}
		if lit, ok := ret.Results[0].(*ast.CompositeLit); ok {
			return compositeStringLiterals(lit)
		}
	}
	return nil
}

func compositeStringLiterals(lit *ast.CompositeLit) []string {
	var out []string
	for _, elt := range lit.Elts {
		basic, ok := elt.(*ast.BasicLit)
		if !ok || basic.Kind != token.STRING {
			continue
		}
		if s, err := strconv.Unquote(basic.Value); err == nil {
			out = append(out, s)
		}
	}
	return out
}

func mergeUniqueStrings(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			if !seen[item] {
				seen[item] = true
				out = append(out, item)
			}
		}
	}
	slices.Sort(out)
	return out
}

func docMentionsID(doc, id string) bool {
	pattern := `(?i)(?:^|[^a-z0-9])` + regexp.QuoteMeta(id) + `(?:$|[^a-z0-9])`
	return regexp.MustCompile(pattern).MatchString(strings.ToLower(doc))
}
