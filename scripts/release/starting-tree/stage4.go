package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/cientry"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

//go:embed templates/stage4-unconfirmed.txt
var closeUnconfirmedText string

// removedText は、一時の module の代わりに置く removed block です。{n} は env を識別子にした名前。
//
//go:embed templates/removed-modules.txt
var removedText string

// releasedProviderText は、手放す間だけ残す、role を引き受けない provider です。{e} は env、{r} はリージョンの式。
//
//go:embed templates/released-provider.txt
var releasedProviderText string

const pendingKey = "pending_envs"

// closeAccount は、env の段4 の変更を木の上で決めます。env のアカウントを立ち上げから外し、管理アカウントの identity root が持つ構成物を、
// 実体を消さずに管理から外します。
func closeAccount(t *tree, o stageOptions, complete string, w io.Writer) error {
	branches, err := t.read(branchesFile)
	if err != nil {
		return err
	}

	names, err := branchNames(branches, []string{o.env})
	if err != nil {
		return err
	}

	_, _ = fmt.Fprint(w, fill(closeUnconfirmedText, map[string]string{"env": o.env, "branch": names[0]}))

	if !o.confirmed && !o.dry {
		return errUnconfirmed
	}

	// 許可の行は、消す前の期待値から作る。
	expected, err := t.read(bootstrappingPlanFile)
	if err != nil {
		return err
	}

	denied, err := completeFile(t, complete, expectedPlanFile)
	if err != nil {
		return err
	}

	for _, e := range []struct {
		file string
		edit func(string) (string, error)
	}{
		{adminIdentity, func(s string) (string, error) { return releaseModules(s, o.env) }},
		{adminProvidersFile, func(s string) (string, error) { return releaseProvider(s, o.env) }},
		{adminImportsTest, func(s string) (string, error) { return closeImportsTest(s, o.env) }},
		{identityRoot(o.env) + "imports.tf", func(s string) (string, error) { return setDefault(s, importSwitch, cty.True, "false") }},
		{pendingenvs.DeclFile, func(s string) (string, error) { return dropPending(s, o.env) }},
		{policyDeclFile, func(s string) (string, error) { return releasePolicy(s, expected, o.env, o.issue) }},
		{expectedPlanFile, func(s string) (string, error) { return restoreLine(s, denied, deniedBootstrap(o.env)) }},
	} {
		if err := t.edit(e.file, e.edit); err != nil {
			return err
		}
	}

	for _, f := range []string{bootstrapProvidersTest, bootstrappingPlanFile} {
		if err := t.remove(f); err != nil {
			return err
		}
	}

	return nil
}

// readyToClose は、env の段4 を始められる木かを確かめます。始められなければ errNotReady で、足りないものをまとめて名指します。
func readyToClose(t *tree, env string) error {
	main, err := t.read(adminIdentity)
	if err != nil {
		return err
	}

	if _, err := bootstrappingRange(main, env); err != nil {
		return err
	}

	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, t.root)
	if err != nil {
		return err
	}

	if !slices.Contains(envs.Pending, env) {
		return xerrors.Wrapf(errNotReady, "%s は、立ち上げの途中の env として %s に載っていません", env, pendingKey)
	}

	// env の root は、在って、まだ宣言に載っているのが正しい。
	envs.Pending = slices.DeleteFunc(slices.Clone(envs.Pending), func(e string) bool { return e == env })

	placed, bad := placedMembers(t, envs)
	if !slices.Contains(placed, env) {
		return xerrors.Wrapf(errNotReady, "%s の root がそろっていません。段3 を先に終えてください", env)
	}

	return allClear(t, env, bad, []func(*tree, string) ([]string, error){
		identityValueProblems, temporaryProblems, importedProblems, placedInstanceProblems, policyProblems, branchMarkProblems,
		reviewerProblems, openedProblems, memberProviderProblems, trustProblems, countedProblems,
	})
}

// importedProblems は、env の取り込みの切り替えが有効で、ほかのメンバーのものが戻っていることを確かめます。
func importedProblems(t *tree, env string) ([]string, error) {
	bad, err := importProblems(t, env)
	if err != nil {
		return nil, err
	}

	file := identityRoot(env) + "imports.tf"
	bad = slices.DeleteFunc(bad, func(s string) bool { return strings.HasPrefix(s, file+" ") })

	src, err := t.read(file)
	if err != nil {
		return nil, err
	}

	if _, err := setDefault(src, importSwitch, cty.True, "false"); err != nil {
		bad = append(bad, fmt.Sprintf("%s の variable %s の default が true ではありません", file, importSwitch))
	}

	return bad, nil
}

// countedProblems は、env の identity root の plan を走らせる検査の行と入口が在ることを確かめます。無いと、手放す Pull Request でメンバーの
// plan が見られません。
func countedProblems(t *tree, env string) ([]string, error) {
	var bad []string

	checks, err := t.read(checksFile)
	if err != nil {
		return nil, err
	}

	rows, _, err := children(checks, "checks")
	if err != nil {
		return nil, err
	}

	ids, err := rowIDs(checks, "plan_env", rows)
	if err != nil {
		return nil, err
	}

	if n := count(ids, env); n != 1 {
		bad = append(bad, fmt.Sprintf("%s に、plan_env が %s の行が %d 個です", checksFile, env, n))
	}

	targets, err := t.read(makeFile)
	if err != nil {
		return nil, err
	}

	if target := "ci-plan-" + env + "-identity"; !strings.Contains("\n"+targets, "\n"+target+":") {
		bad = append(bad, fmt.Sprintf("%s に %s がありません", makeFile, target))
	}

	return bad, nil
}

// temporaryBlocks は、段2 が main.tf に置いた、env の立ち上げの間だけの block です。
func temporaryBlocks(env string) []block {
	out := []block{
		{kind: "module", labels: []string{stateBackend + "_" + identifier(env)}},
		{kind: "module", labels: []string{deploymentIdentity + "_" + identifier(env)}},
		{kind: "locals", attrs: []string{"member_break_glass_arns"}},
	}

	// sample:begin
	out = append(out, block{kind: "locals", attrs: []string{"member_" + retiringKeyARN, "member_" + retiringKeyID}})
	// sample:end

	if env == cientry.LedgerEnv {
		out = append(out, block{kind: "locals", attrs: slices.Sorted(slices.Values(append([]string{"account_ids"}, auditLocals...)))})
	}

	return out
}

// releaseModules は、管理アカウントの main.tf で、env を立ち上げから外し、一時の module を removed block に替えます。
func releaseModules(src, env string) (string, error) {
	r, err := bootstrappingRange(src, env)
	if err != nil {
		return "", err
	}

	out, err := dropBlocks(src[:r.Start.Byte]+"[]"+src[r.End.Byte:], temporaryBlocks(env))
	if err != nil {
		return "", err
	}

	return out + fill(removedText, map[string]string{"env": env, "n": identifier(env)}), nil
}

// bootstrapBlocks は、段2 が providers.tf に置いた、引き受ける role を選ぶ仕組みです。
var bootstrapBlocks = []block{
	{kind: "data", labels: []string{"aws_caller_identity", "current"}},
	{kind: "data", labels: []string{"aws_partition", "current"}},
	{kind: "data", labels: []string{bootstrapSessionData, "current"}},
	{kind: "locals", attrs: []string{"bootstrap_role", "bootstrap_role_arns", "bootstrap_session_kind", "bootstrap_session_names"}},
}

// releaseProvider は、env のアカウントへ入る provider を、role を引き受けない形に替え、role を選ぶ仕組みを消します。
func releaseProvider(src, env string) (string, error) {
	r, err := readSource(src)
	if err != nil {
		return "", err
	}

	want := memberProvider(env)

	b, err := onlyBlock(src, r.body, want)
	if err != nil {
		return "", err
	}

	region := r.attr(b.Body, "region")
	if region == "" {
		return "", xerrors.Wrapf(errShape, "%s に region がありません", want)
	}

	if src, err = replaceBlock(src, want, fill(releasedProviderText, map[string]string{"e": env, "r": region})); err != nil {
		return "", err
	}

	return dropBlocks(src, bootstrapBlocks)
}

// closeImportsTest は、管理アカウントの root のテストを、立ち上げの中のアカウントが無いことを見る形に戻します。env の provider の mock は、
// provider が残る間は要ります。
func closeImportsTest(src, env string) (string, error) {
	src, err := replaceOnce(src, openedCondition(env), closedCondition)
	if err != nil {
		return "", err
	}

	if src, err = replaceOnce(src, openedMessage(env), closedMessage); err != nil {
		return "", err
	}

	return closeMockedOutput(src, env)
}

// dropPending は、立ち上げの終わっていない env の宣言から env を外します。最後の1つなら、鍵ごと外します。
func dropPending(src, env string) (string, error) {
	kids, _, err := children(src, rootDeclKey, pendingKey)
	if err != nil {
		return "", err
	}

	var left []string

	for _, k := range kids {
		if v := src[k.value:k.end]; v != strconv.Quote(env) {
			left = append(left, v)
		}
	}

	if n := len(kids) - len(left); n != 1 {
		return "", xerrors.Wrapf(errShape, "%s の %s が %d 個です", pendingKey, env, n)
	}

	if len(left) == 0 {
		src, _, err = dropChildren(src, func(key, _ string) (bool, error) { return key == pendingKey, nil }, rootDeclKey)
	} else {
		src, err = replaceValue(src, "["+strings.Join(left, ", ")+"]", rootDeclKey, pendingKey)
	}

	if err != nil {
		return "", err
	}

	return valid(src)
}

// releasePolicy は、Policy の宣言から一時の module を見せる行を外し、手放すことの許可を足します。expected は、一時の module の plan の期待値。
func releasePolicy(src, expected, env string, issue int) (string, error) {
	src, n, err := dropChildren(src, func(key, _ string) (bool, error) { return key == realPlanRoot || key == mockPlanRoot, nil }, "policy_plan", "state_backend", "instances")
	if err != nil {
		return "", err
	}

	if n != 2 { //nolint:mnd // 本物の plan と mock の plan
		return "", xerrors.Wrapf(errShape, "state_backend.instances の一時の module の行が %d 個です", n)
	}

	if src, err = allowForget(src, expected, env); err != nil {
		return "", err
	}

	if env == promotionEnv {
		if src, err = exemptPreview(src, env, issue); err != nil {
			return "", err
		}
	}

	return valid(src)
}

// releaseReason は、手放す resource の許可に書く理由です。
func releaseReason(env string) string {
	return fmt.Sprintf("立ち上げを閉じる。%s の identity root（env/%s/identity）が取り込んで持つ（repository-wide/ADR-0604 決定6）", env, env)
}

// allowForget は、一時の module の resource のうち、保護の対象の型のものを、管理から外すことだけの許可に足します。
func allowForget(src, expected, env string) (string, error) {
	var decl struct {
		Plan struct {
			Protected struct {
				Types []string `json:"protected_types"`
			} `json:"stateful_protection"`
		} `json:"policy_plan"`
	}
	if err := json.Unmarshal([]byte(src), &decl); err != nil {
		return "", xerrors.Join(errShape, err)
	}

	var rows []string

	for line := range strings.Lines(expected) {
		address, ok := strings.CutPrefix(strings.TrimSpace(line), "add ")
		if !ok {
			continue
		}

		kind, err := resourceType(address)
		if err != nil {
			return "", err
		}

		if !slices.Contains(decl.Plan.Protected.Types, kind) {
			continue
		}

		// 一時の module の外の resource は、管理アカウント自身のもの。手放す許可を書くと、消えても Policy が止めない。
		if !slices.ContainsFunc(temporaryModules(env), func(m string) bool { return strings.HasPrefix(address, m+".") }) {
			return "", xerrors.Wrapf(errShape, "%s に、%s の一時の module の外の %s が在ります", bootstrappingPlanFile, env, kind)
		}

		row, err := jsonRow([][2]any{{"address", address}, {"actions", []string{"forget"}}, {"reason", releaseReason(env)}})
		if err != nil {
			return "", err
		}

		rows = append(rows, row)
	}

	if len(rows) == 0 {
		return "", xerrors.Wrapf(errShape, "%s に、保護の対象の resource がありません", bootstrappingPlanFile)
	}

	rowsPath := []string{"policy_plan", "stateful_protection", "allow", realPlanRoot}
	allowPath := rowsPath[:len(rowsPath)-1]

	kids, _, err := children(src, allowPath...)
	if err != nil {
		return "", err
	}

	if !slices.ContainsFunc(kids, func(k span) bool { return k.key == realPlanRoot }) {
		if src, err = addItems(src, []string{fmt.Sprintf("%q: []", realPlanRoot)}, allowPath...); err != nil {
			return "", err
		}
	}

	return addItems(src, rows, rowsPath...)
}

// exemptPreview は、Prod のアカウントを閉じると予告を通らずに Prod へ届く文を、宣言に足します。
func exemptPreview(src, env string, issue int) (string, error) {
	var rows []string

	for _, policy := range []string{"deny-enable-region", "deny-bootstrap-role"} {
		row, err := jsonRow([][2]any{
			{"policy", policy}, {"statement", closingStatements[policy]},
			{"reason", env + " の立ち上げを閉じる。閉じたアカウントだけに届く文なので、NonProd で予告できない"}, {"issue", issue},
		})
		if err != nil {
			return "", err
		}

		rows = append(rows, row)
	}

	return addItems(src, rows, "policy_plan", "organization_baseline", "prod_without_preview")
}

// resourceType は、resource のアドレスの型の名前です。
func resourceType(address string) (string, error) {
	t, diags := hclsyntax.ParseTraversalAbs([]byte(address), "", hcl.InitialPos)
	if diags.HasErrors() {
		return "", xerrors.Join(errShape, diags)
	}

	var names []string

	for _, step := range t {
		switch s := step.(type) {
		case hcl.TraverseRoot:
			names = append(names, s.Name)
		case hcl.TraverseAttr:
			names = append(names, s.Name)
		}
	}

	// module.<名前> の並びの後に、型と名前が続く。
	if len(names)%2 != 0 {
		return "", xerrors.Wrap(errShape, "resource のアドレスでない行が在ります")
	}

	return names[len(names)-2], nil
}

// restoreLine は、complete に在る行 line を、complete での並びのとおりに src へ戻します。src に既に在るか、complete にちょうど1つ無ければ
// errShape。
func restoreLine(src, complete, line string) (string, error) {
	have, all := strings.Split(src, "\n"), strings.Split(complete, "\n")
	if n := count(all, line); n != 1 || slices.Contains(have, line) {
		return "", xerrors.Wrapf(errShape, "戻す行 %q が、完成の木に %d 個か、いまの木に既に在ります", line, n)
	}

	at := slices.Index(all, line)

	for _, before := range slices.Backward(all[:at]) {
		if before != "" && count(have, before) == 1 {
			return strings.Join(slices.Insert(have, slices.Index(have, before)+1, line), "\n"), nil
		}
	}

	for _, after := range all[at+1:] {
		if after != "" && count(have, after) == 1 {
			return strings.Join(slices.Insert(have, slices.Index(have, after), line), "\n"), nil
		}
	}

	return "", xerrors.Wrapf(errShape, "%q を戻す位置が決まりません", line)
}
