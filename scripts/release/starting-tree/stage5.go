package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/cientry"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

//go:embed templates/stage5-unconfirmed.txt
var tidyUnconfirmedText string

// serviceTrustText は、払い出しで信頼するリポジトリを人に見せる文です。{service} は、完成の木に在る値の字面。
//
//go:embed templates/stage5-service.txt
var serviceTrustText string

const stageFourFirst = "。段4 を先に終えてください"

// tidyAccount は、env の段5 の変更を木の上で決めます。手放す間だけ要るものを管理アカウントの identity root と Policy の宣言から消し、払い出す env
// では、その identity root の払い出しを始めます。終えた木に、立ち上げの残りは在りません。
func tidyAccount(t *tree, o stageOptions, complete string, w io.Writer) error {
	branches, err := t.read(branchesFile)
	if err != nil {
		return err
	}

	names, err := branchNames(branches, []string{managementEnv, o.env})
	if err != nil {
		return err
	}

	_, _ = fmt.Fprint(w, fill(tidyUnconfirmedText, map[string]string{"admin": names[0], "env": o.env, "branch": names[1]}))

	if provisions(o.env) {
		trusted, err := trustedService(t, complete, o.env)
		if err != nil {
			return err
		}

		_, _ = fmt.Fprint(w, fill(serviceTrustText, map[string]string{"env": o.env, "service": trusted}))
	}

	if !o.confirmed && !o.dry {
		return errUnconfirmed
	}

	for _, e := range []struct {
		file string
		want []block
	}{
		{adminIdentity, removedBlocks(o.env)},
		{adminProvidersFile, []block{memberProvider(o.env)}},
		{adminImportsTest, mockBlocks(o.env)},
		{adminPolicyInputTest, mockBlocks(o.env)},
	} {
		if err := t.edit(e.file, func(s string) (string, error) { return dropBlocks(s, e.want) }); err != nil {
			return err
		}
	}

	if err := tidyDeclaration(t, o.env); err != nil {
		return err
	}

	if provisions(o.env) {
		if err := provisionRoot(t, complete, o.env); err != nil {
			return err
		}
	}

	return allClear(t, o.env, nil, []func(*tree, string) ([]string, error){leftovers})
}

// readyToTidy は、env の段5 を始められる木かを確かめます。始められなければ errNotReady で、足りないものをまとめて名指します。
func readyToTidy(t *tree, env string) error {
	main, err := t.read(adminIdentity)
	if err != nil {
		return err
	}

	if _, err := bootstrappingRange(main); err != nil {
		return err
	}

	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, t.root)
	if err != nil {
		return err
	}

	if slices.Contains(envs.Pending, env) {
		return xerrors.Wrapf(errNotReady, "%s が %s に残っています%s", env, pendingKey, stageFourFirst)
	}

	_, bad := placedMembers(t, envs)

	return allClear(t, env, bad, []func(*tree, string) ([]string, error){
		releasedProblems, identityValueProblems, bootstrapProblems, importProblems, closedImportProblems, instanceProblems, branchMarkProblems, reviewerProblems, countedProblems,
	})
}

// closedImportProblems は、env の identity root に取り込みの切り替えが在り、戻してあることを確かめます。[importProblems] は、在るものしか
// 見ません。
func closedImportProblems(t *tree, env string) ([]string, error) {
	file := identityRoot(env) + "imports.tf"
	if !t.has(file) {
		return []string{file + " がありません"}, nil
	}

	src, err := t.read(file)
	if err != nil {
		return nil, err
	}

	if _, err := setDefault(src, importSwitch, cty.False, "true"); err != nil {
		return []string{fmt.Sprintf("%s の variable %s の default が false ではありません%s", file, importSwitch, stageFourFirst)}, nil //nolint:nilerr // 所見に替える
	}

	n := 0

	if err := eachBlock(t, []string{path.Dir(file)}, func(_ string, b *hclsyntax.Block) {
		if b.Type == "variable" && slices.Equal(b.Labels, []string{importSwitch}) {
			n++
		}
	}); err != nil {
		return nil, err
	}

	if n != 1 {
		return []string{fmt.Sprintf("%s に variable %s が %d 個在ります", path.Dir(file), importSwitch, n)}, nil
	}

	return nil, nil
}

// releasedProblems は、管理アカウントの identity root に、env を手放す removed の組と provider だけが、1つずつ在ることを確かめます。
func releasedProblems(t *tree, env string) ([]string, error) {
	got := map[string]int{}

	err := eachBlock(t, []string{path.Clean(adminIdentityDir)}, func(_ string, b *hclsyntax.Block) {
		if name := releasedName(b); name != "" {
			got[name]++
		}
	})
	if err != nil {
		return nil, err
	}

	var bad []string

	want := []string{"provider の alias " + env}
	for _, m := range temporaryModules(env) {
		want = append(want, "removed "+m)
	}

	for _, name := range want {
		if got[name] != 1 {
			bad = append(bad, fmt.Sprintf("%s の %s が %d 個です%s", adminIdentityDir, name, got[name], stageFourFirst))
		}

		delete(got, name)
	}

	for _, name := range slices.Sorted(maps.Keys(got)) {
		bad = append(bad, fmt.Sprintf("%s に、%s を手放すものでない %s が在ります", adminIdentityDir, env, name))
	}

	return bad, nil
}

// releasedName は、立ち上げの残りの b の名前です。段4 の残す形と違えば、違いを添えます。残りでなければ空。
func releasedName(b *hclsyntax.Block) string {
	name := leftover(b)
	if name == "" {
		return ""
	}

	switch b.Type {
	case "removed":
		name += " " + releasedModule(b)
		if !keepsResources(b) {
			name += "（destroy が false でない）"
		}
	case "provider":
		if slices.ContainsFunc(b.Body.Blocks, func(in *hclsyntax.Block) bool { return in.Type == "assume_role" }) {
			name += "（role を引き受けたまま）"
		} else if !plainProvider(b) {
			name += "（alias と region のほかの設定が在る）"
		}
	default:
	}

	return name
}

// plainProvider は、b が、段4 の残す alias と region だけの provider かを返します。段5 は丸ごと消すので、ほかの設定が在れば人が足したもの。
func plainProvider(b *hclsyntax.Block) bool {
	return len(b.Body.Blocks) == 0 && slices.Equal(slices.Sorted(maps.Keys(b.Body.Attributes)), []string{"alias", "region"})
}

// releasedModule は、removed block の b が手放す module のアドレスです。module の1つを指していなければ空。
func releasedModule(b *hclsyntax.Block) string {
	a := b.Body.Attributes["from"]
	if a == nil {
		return ""
	}

	from, diags := hcl.AbsTraversalForExpr(a.Expr)
	if diags.HasErrors() || len(from) != 2 || from.RootName() != "module" {
		return ""
	}

	name, ok := from[1].(hcl.TraverseAttr)
	if !ok {
		return ""
	}

	return "module." + name.Name
}

// keepsResources は、removed block の b が、実体を消さないこと（lifecycle の destroy が字面の false）を返します。
func keepsResources(b *hclsyntax.Block) bool {
	if len(b.Body.Blocks) != 1 || b.Body.Blocks[0].Type != "lifecycle" {
		return false
	}

	a := b.Body.Blocks[0].Body.Attributes["destroy"]
	if a == nil {
		return false
	}

	v, diags := a.Expr.Value(nil)

	return !diags.HasErrors() && v.RawEquals(cty.False)
}

// removedBlocks は、段4 が main.tf に置いた、env の構成物を手放す block です。
func removedBlocks(env string) []block {
	modules := temporaryModules(env)

	out := make([]block, 0, len(modules))
	for _, m := range modules {
		out = append(out, block{kind: "removed", target: m})
	}

	return out
}

// memberProvider は、管理アカウントの identity root の、env のアカウントの provider です。
func memberProvider(env string) block {
	return block{kind: "provider", labels: []string{"aws"}, alias: env}
}

// mockBlocks は、段2 が管理アカウントの root のテストに足した、env のアカウントの provider の mock と、そのアカウントの差し替えです。
func mockBlocks(env string) []block {
	return []block{
		{kind: "mock_provider", labels: []string{"aws"}, alias: env},
		{kind: "override_resource", target: memberAccount(env)},
	}
}

// tidyDeclaration は、Policy の宣言から、env を手放すための許可を消します。
func tidyDeclaration(t *tree, env string) error {
	before, err := t.read(policyDeclFile)
	if err != nil {
		return err
	}

	after, err := dropAllowances(before, env)
	if err != nil {
		return xerrors.Wrap(err, policyDeclFile)
	}

	// 段4 の apply が途中で止まると、当て終えた許可は段5 の前に消える（docs/setup/member-bootstrap.md の、立ち上げを閉じる節）。1つも残っていなくてもよい。
	if after == before {
		return nil
	}

	return t.edit(policyDeclFile, func(string) (string, error) { return after, nil })
}

// dropAllowances は、env の一時の module を管理から外す許可と、env が Prod なら、予告を通らない文の宣言を外します。ほかの変更のための行は残します。
func dropAllowances(src, env string) (string, error) {
	where := []string{"policy_plan", "stateful_protection", "allow"}

	kids, _, err := children(src, where...)
	if err != nil {
		return "", err
	}

	if slices.ContainsFunc(kids, func(k span) bool { return k.key == realPlanRoot }) {
		src, _, err = dropChildren(src, func(_, row string) (bool, error) { return releases(row, env) }, append(slices.Clone(where), realPlanRoot)...)
		if err != nil {
			return "", err
		}

		left, _, err := children(src, append(slices.Clone(where), realPlanRoot)...)
		if err != nil {
			return "", err
		}

		// 空の配列を残すと、段4 の前の木に戻らない。当て終えた許可が先に消えた木でも、同じ。
		if len(left) == 0 {
			if src, _, err = dropChildren(src, func(key, _ string) (bool, error) { return key == realPlanRoot, nil }, where...); err != nil {
				return "", err
			}
		}
	}

	if env == promotionEnv {
		if src, _, err = dropChildren(src, closes, "policy_plan", "organization_baseline", "prod_without_preview"); err != nil {
			return "", err
		}
	}

	return valid(src)
}

// releases は、stateful_protection.allow の行 row が、env の一時の module の中の resource を指すかを返します。
func releases(row, env string) (bool, error) {
	address, _, err := stringField(row, "address")
	if err != nil {
		return false, err
	}

	return slices.ContainsFunc(temporaryModules(env), func(m string) bool { return strings.HasPrefix(address, m+".") }), nil
}

// closes は、prod_without_preview の行 row が、Prod のアカウントを閉じるときに足した文かを返します。
func closes(_, row string) (bool, error) {
	var e struct {
		Policy    string `json:"policy"`
		Statement string `json:"statement"`
	}
	if err := json.Unmarshal([]byte(row), &e); err != nil {
		return false, xerrors.Join(errShape, err)
	}

	return e.Statement != "" && closingStatements[e.Policy] == e.Statement, nil
}

// trustedService は、払い出しが完成の木から戻す、サービスの基盤の側の値の字面です。完成の木を配った側のリポジトリが入っていることがある。
func trustedService(t *tree, complete, env string) (string, error) {
	src, err := completeFile(t, complete, identityRoot(env)+rootMain)
	if err != nil {
		return "", err
	}

	r, err := readSource(src)
	if err != nil {
		return "", err
	}

	b, err := r.module(deploymentIdentity)
	if err != nil {
		return "", err
	}

	service := r.attr(b.Body, "service")
	if service == "" {
		return "", xerrors.Wrapf(errShape, "完成の木の %s%s の module.%s に service がありません", identityRoot(env), rootMain, deploymentIdentity)
	}

	return service, nil
}

// provisionRoot は、env の identity root の払い出しを、完成の木の形で始めます。
func provisionRoot(t *tree, complete, env string) error {
	dir := identityRoot(env)
	current, from := rootFiles{}, rootFiles{}

	for _, f := range []string{rootMain, rootImportsTest, rootPolicyInput} {
		var err error
		if current[f], err = t.read(dir + f); err != nil {
			return err
		}

		if from[f], err = completeFile(t, complete, dir+f); err != nil {
			return err
		}
	}

	sample, err := completeFile(t, complete, identityRoot(cientry.LedgerEnv)+rootImportsTest)
	if err != nil {
		return err
	}

	absent, err := absentRun(sample, cientry.LedgerEnv, env)
	if err != nil {
		return err
	}

	on, err := reprovision(current, from, absent)
	if err != nil {
		return xerrors.Wrap(err, dir)
	}

	for _, f := range slices.Sorted(maps.Keys(on)) {
		if err := t.edit(dir+f, func(string) (string, error) { return on[f], nil }); err != nil {
			return err
		}
	}

	return nil
}

// remainingStages は、env を1つ済ませた後に、新しい組織の立ち上げに残る段を1行で述べます。
func remainingStages(t *tree) (string, error) {
	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, t.root)
	if err != nil {
		return "", err
	}

	const ledger = "運用の台帳を置く監査の段 " + auditLedger + "、台帳の鍵の引き当てへ替えて立ち上げを終える監査の段 " + auditLedgerKey

	if len(envs.Pending) == 0 {
		return "残りの段: " + ledger, nil
	}

	held, err := withheldGroups(t.read)
	if err != nil {
		return "", err
	}

	var stages []string

	// 監査の段は、それを前に求める最初の env の直前に置く。
	for _, env := range placementOrder {
		if !slices.Contains(envs.Pending, env) {
			continue
		}

		held = slices.DeleteFunc(held, func(g auditGroup) bool {
			due := g.step == auditConfig || g.step == auditReader && slices.Contains(serviceEnvs, env)
			if due {
				stages = append(stages, "監査の段 "+g.step)
			}

			return due
		})
		stages = append(stages, env+" の段1 から段5")
	}

	return fmt.Sprintf("残りの段: %s、その後に%s", strings.Join(stages, "、"), ledger), nil
}
