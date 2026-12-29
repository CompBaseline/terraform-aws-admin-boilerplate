package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/bringup"
	"scripts/lib/cientry"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

const (
	adminIdentityDir  = "env/admin/identity/"
	adminImportsTest  = adminIdentityDir + "tests/imports.tftest.hcl"
	expectedPlanFile  = "docs/setup/scripts/check-plan.expected"
	bootstrappingName = "bootstrapping"
	bringingUpKey     = "bringing_up"
	exampleInstances  = "state-backend"
	importSwitch      = "import_bootstrap"
	// bootstrapSessionData は、メンバーのアカウントへ入る provider だけが読む data source の型。
	bootstrapSessionData = "aws_iam_session_context"

	bootstrapProvidersTest = adminIdentityDir + "tests/bootstrap-providers.tftest.hcl"
	bootstrappingPlanFile  = "docs/setup/scripts/check-plan-bootstrapping.expected"

	closedCondition = "condition     = keys(module.organization_baseline.bootstrapping_account_ids) == []"
	closedMessage   = `error_message = "管理アカウントの identity root が、立ち上げにアカウントを入れています（5つのメンバーアカウントはすべて閉じたまま）。"`
)

var (
	errNotReady = xerrors.New("❌ この env の段を始められる木ではありません")

	// bootstrapLocals は、メンバーのアカウントへ入る provider が読む local。
	bootstrapLocals = []string{"bootstrap_session_kind", "bootstrap_role", "bootstrap_role_arns", "bootstrap_session_names", "member_break_glass_arns"}
	// closingStatements は、Prod のアカウントの立ち上げを閉じる変更が、予告なしで当てる文。鍵は policy の名前。
	closingStatements = map[string]string{"deny-enable-region": "DenyUnusedRegions", "deny-bootstrap-role": "DenyOrganizationAccountAccessRole"}
)

// runStage は、メンバーの env を1つ足す段の変更を作業ツリーに作ります。始める条件を満たさなければ、何も書きません。
func runStage(root string, git gitFunc, o stageOptions, w io.Writer) error {
	if o.stage != 1 {
		return xerrors.Wrapf(errUsage, "段 %d はまだ作れません（作れるのは段1 だけです）", o.stage)
	}

	if !slices.Contains(pendingenvs.Members(), o.env) {
		return xerrors.Wrapf(errUsage, "env %q はメンバーの env ではありません", o.env)
	}

	t, err := openTree(root, git)
	if err != nil {
		return err
	}

	// 段1 は完成の木を読まない。段2 で要るので、昇格の前に、見つからないことを知らせる。
	complete, err := findComplete(t, o.complete)
	if err != nil {
		return err
	}

	if err := ready(t, o.env); err != nil {
		return err
	}

	if err := openAccount(t, o.env); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(w, "完成の木: %s\n", complete)
	t.report(w)

	if o.dry {
		_, _ = fmt.Fprintln(w, "ℹ️ 計画だけを出しました。何も書いていません")

		return nil
	}

	if err := t.write(); err != nil {
		return xerrors.Join(errWrite, err, xerrors.New(restoreFailed))
	}

	_, _ = fmt.Fprintf(w, "✅ %s の段1 の変更を作りました。元に戻す: %s\n", o.env, restore)

	return nil
}

type stageOptions struct {
	env, complete string
	stage         int
	dry           bool
}

// openAccount は、env のアカウントを立ち上げに入れます。立ち上げの中のアカウントには deny-bootstrap-role の SCP が付きません。
func openAccount(t *tree, env string) error {
	if err := t.edit(adminIdentity, func(s string) (string, error) { return setBootstrapping(s, env) }); err != nil {
		return err
	}

	if err := t.edit(adminImportsTest, func(s string) (string, error) {
		s, err := replaceOnce(s, closedCondition, strings.TrimSuffix(closedCondition, "[]")+fmt.Sprintf("[%q]", env))
		if err != nil {
			return "", err
		}

		return replaceOnce(s, closedMessage, fmt.Sprintf(`error_message = "管理アカウントの identity root が立ち上げに入れるのは %s だけです（ほかのメンバーアカウントは閉じたまま）。"`, env))
	}); err != nil {
		return err
	}

	return t.edit(expectedPlanFile, func(s string) (string, error) {
		return replaceOnce(s, fmt.Sprintf("add module.organization_baseline.module.organization.aws_organizations_policy_attachment.this[%q]\n", "deny-bootstrap-role/"+env), "")
	})
}

func replaceOnce(src, from, to string) (string, error) {
	if n := strings.Count(src, from); n != 1 {
		return "", xerrors.Wrapf(errShape, "%q が %d 個です", strings.TrimSpace(from), n)
	}

	return strings.Replace(src, from, to, 1), nil
}

// setBootstrapping は、organization_baseline の呼び出しの、空の bootstrapping を env だけの一覧に替えます。
func setBootstrapping(src, env string) (string, error) {
	r, err := emptyBootstrapping(src)
	if err != nil {
		return "", err
	}

	return src[:r.Start.Byte] + fmt.Sprintf("[%q]", env) + src[r.End.Byte:], nil
}

// emptyBootstrapping は、organization_baseline の呼び出しの bootstrapping の位置を返します。空の一覧でなければ errNotReady。
func emptyBootstrapping(src string) (hcl.Range, error) {
	body, err := parseBody(src, adminIdentity)
	if err != nil {
		return hcl.Range{}, err
	}

	for _, b := range body.Blocks {
		if b.Type != "module" || !slices.Equal(b.Labels, []string{"organization_baseline"}) {
			continue
		}

		a, ok := b.Body.Attributes[bootstrappingName]
		if !ok {
			break
		}

		v, diags := a.Expr.Value(nil)
		if diags.HasErrors() || !v.RawEquals(cty.EmptyTupleVal) {
			return hcl.Range{}, xerrors.Wrapf(errNotReady, "%s の %s が空ではありません。前の env の立ち上げを閉じてから始めてください", adminIdentity, bootstrappingName)
		}

		return a.Expr.Range(), nil
	}

	return hcl.Range{}, xerrors.Wrapf(errShape, "%s の organization_baseline の呼び出しに %s がありません", adminIdentity, bootstrappingName)
}

func parseBody(src, file string) (*hclsyntax.Body, error) {
	f, diags := hclsyntax.ParseConfig([]byte(src), file, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, xerrors.Join(errShape, diags)
	}

	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return nil, xerrors.Wrapf(errShape, "%s を読めません", file)
	}

	return body, nil
}

// ready は、env の段1 を始められる木かを確かめます。足りなければ errNotReady です。pending_envs に無い env と、空でない
// bootstrapping は、それだけを名指します。ほかは、足りないものをすべて名指します。
func ready(t *tree, env string) error {
	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, t.root)
	if err != nil {
		return err
	}

	if !slices.Contains(envs.Unplaced, env) {
		return xerrors.Wrapf(errNotReady, "%s は、root の無い env として pending_envs に載っていません", env)
	}

	placed, bad, err := placedMembers(t.root, envs)
	if err != nil {
		return err
	}

	bad = append(bad, orderProblems(env, placed)...)

	for _, f := range []func(*tree, string) ([]string, error){identityProblems, bootstrapProblems, importProblems, instanceProblems, policyProblems, branchProblems, environmentProblems, fragmentProblems} {
		more, err := f(t, env)
		if err != nil {
			return err
		}

		bad = append(bad, more...)
	}

	if len(bad) != 0 {
		return xerrors.Wrapf(errNotReady, "\n  - %s", strings.Join(bad, "\n  - "))
	}

	return nil
}

// placedMembers は、root を2つとも持つメンバーの env と、root の有無が pending_envs と食い違う env の所見を返します。root が在るのに
// 載っている env は、立ち上げを終えていません（RT601）。
func placedMembers(root string, envs pendingenvs.Envs) ([]string, []string, error) {
	var placed, bad []string

	for _, env := range pendingenvs.Members() {
		n, err := pendingenvs.PlacedRoots(os.ReadDir, root, env)
		if err != nil {
			return nil, nil, err
		}

		pending := slices.Contains(envs.Pending, env)

		if n == len(rootDirs(env)) {
			placed = append(placed, env)

			if pending {
				bad = append(bad, fmt.Sprintf("%s は root が在るのに pending_envs に残っています。立ち上げを終えて外してから始めてください", env))
			}
		} else if !pending {
			bad = append(bad, fmt.Sprintf("%s は root がそろっていないのに、pending_envs に載っていません", env))
		}
	}

	return placed, bad, nil
}

// orderProblems は、env を足す順に反するものを返します。log-archive は、ほかの env が記録を送る先。prd の昇格は、dev と stg の
// 両方のデプロイブランチを先行に持つ。
func orderProblems(env string, placed []string) []string {
	var need, bad []string

	if env != cientry.LedgerEnv {
		need = append(need, cientry.LedgerEnv)
	}

	if env == promotionEnv {
		need = append(need, "dev", "stg")
	}

	for _, n := range need {
		if !slices.Contains(placed, n) {
			bad = append(bad, fmt.Sprintf("%s より先に %s を置いてください", env, n))
		}
	}

	return bad
}

// identityProblems は、管理アカウントの identity root に、bootstrap の途中の値か、立ち上げの残りが在れば返します。
func identityProblems(t *tree, _ string) ([]string, error) {
	var bad []string

	main, err := t.read(adminIdentity)
	if err != nil {
		return nil, err
	}

	if _, err := emptyBootstrapping(main); err != nil {
		return nil, err
	}

	for name, want := range map[string]cty.Value{"identity_center_enabled": cty.True, executorKey: cty.NullVal(cty.DynamicPseudoType)} {
		if _, err := setLocal(main, name, want, ""); err != nil {
			bad = append(bad, fmt.Sprintf("%s の local.%s が、bootstrap を終えた後の値ではありません", adminIdentity, name))
		}
	}

	slices.Sort(bad)

	for _, f := range t.files(func(f string) bool {
		rest, ok := strings.CutPrefix(f, adminIdentityDir)

		return ok && !strings.Contains(rest, "/") && strings.HasSuffix(rest, ".tf")
	}) {
		src, err := t.read(f)
		if err != nil {
			return nil, err
		}

		body, err := parseBody(src, f)
		if err != nil {
			return nil, err
		}

		for _, b := range body.Blocks {
			if left := leftover(b); left != "" {
				bad = append(bad, fmt.Sprintf("%s に、立ち上げの残りの %s が在ります", f, left))
			}
		}
	}

	return bad, nil
}

// leftover は、b が立ち上げの間だけ置くブロック（メンバーの env の一時の module と provider、手放す removed）なら、その名前を返します。
func leftover(b *hclsyntax.Block) string {
	if b.Type == "removed" {
		return "removed"
	}

	for _, env := range pendingenvs.Members() {
		name := strings.ReplaceAll(env, "-", "_")

		if b.Type == "module" && len(b.Labels) == 1 && slices.Contains(temporaryModules(env), "module."+b.Labels[0]) {
			return "module." + b.Labels[0]
		}

		if a, ok := b.Body.Attributes["alias"]; ok && b.Type == "provider" {
			if v, diags := a.Expr.Value(nil); !diags.HasErrors() && v.RawEquals(cty.StringVal(name)) {
				return "provider の alias " + name
			}
		}
	}

	return ""
}

// temporaryModules は、立ち上げの間だけ管理アカウントの identity root に置く、env の module のアドレスです。
func temporaryModules(env string) []string {
	name := strings.ReplaceAll(env, "-", "_")

	return []string{"module.state_backend_" + name, "module.deployment_identity_" + name}
}

// bootstrapProblems は、メンバーのアカウントへ入る provider の仕組みと、立ち上げの間だけのファイルが残っていれば返します。どれも、
// 立ち上げの中のアカウントが無くなったら消し、次の env の段2 で戻すものです。
func bootstrapProblems(t *tree, _ string) ([]string, error) {
	var bad []string

	for _, f := range []string{bootstrapProvidersTest, bootstrappingPlanFile} {
		if t.tracked[f] {
			bad = append(bad, f+" が残っています")
		}
	}

	for _, f := range []string{adminIdentity, adminIdentityDir + "providers.tf"} {
		if !t.tracked[f] {
			continue
		}

		src, err := t.read(f)
		if err != nil {
			return nil, err
		}

		body, err := parseBody(src, f)
		if err != nil {
			return nil, err
		}

		for _, b := range body.Blocks {
			if b.Type == "data" && len(b.Labels) == 2 && b.Labels[0] == bootstrapSessionData {
				bad = append(bad, fmt.Sprintf("%s に data.%s.%s が残っています", f, b.Labels[0], b.Labels[1]))
			}

			for _, name := range bootstrapLocals {
				if _, ok := b.Body.Attributes[name]; ok && b.Type == "locals" {
					bad = append(bad, fmt.Sprintf("%s に local.%s が残っています", f, name))
				}
			}
		}
	}

	return bad, nil
}

// importProblems は、取り込みの切り替えを戻していないメンバーの identity root を返します（RT403）。
func importProblems(t *tree, _ string) ([]string, error) {
	var bad []string

	dirs := make([]string, 0, len(pendingenvs.Members()))
	for _, env := range pendingenvs.Members() {
		dirs = append(dirs, "env/"+env+"/identity")
	}

	for _, f := range t.files(func(f string) bool { return strings.HasSuffix(f, ".tf") && slices.Contains(dirs, path.Dir(f)) }) {
		src, err := t.read(f)
		if err != nil {
			return nil, err
		}

		body, err := parseBody(src, f)
		if err != nil {
			return nil, err
		}

		for _, b := range body.Blocks {
			if b.Type != "variable" || !slices.Equal(b.Labels, []string{importSwitch}) {
				continue
			}

			a, ok := b.Body.Attributes["default"]
			if !ok {
				bad = append(bad, fmt.Sprintf("%s の variable %s に default がありません", f, importSwitch))

				continue
			}

			if v, diags := a.Expr.Value(nil); diags.HasErrors() || !v.RawEquals(cty.False) {
				bad = append(bad, fmt.Sprintf("%s の variable %s の default が false ではありません", f, importSwitch))
			}
		}
	}

	return bad, nil
}

// policyProblems は、Policy の宣言に、立ち上げの間だけの値か許可が残っていれば返します。ほかの変更のための許可は見ません。
func policyProblems(t *tree, _ string) ([]string, error) {
	src, err := t.read(policyDeclFile)
	if err != nil {
		return nil, err
	}

	var decl struct {
		Plan struct {
			Executor  json.RawMessage `json:"bootstrap_executor_user_name"`
			Protected struct {
				Allow map[string][]struct {
					Address string `json:"address"`
				} `json:"allow"`
			} `json:"stateful_protection"`
			Baseline struct {
				Exceptions []struct {
					Policy    string `json:"policy"`
					Statement string `json:"statement"`
				} `json:"prod_without_preview"`
			} `json:"organization_baseline"`
		} `json:"policy_plan"`
	}
	if err := json.Unmarshal([]byte(src), &decl); err != nil {
		return nil, xerrors.Join(errShape, err)
	}

	var bad []string

	// 鍵の無い宣言も、値を戻し終えていない。
	if string(decl.Plan.Executor) != "null" {
		bad = append(bad, fmt.Sprintf("%s の %s が null ではありません", policyDeclFile, executorKey))
	}

	for _, a := range decl.Plan.Protected.Allow["admin-identity"] {
		for _, env := range pendingenvs.Members() {
			for _, m := range temporaryModules(env) {
				if strings.HasPrefix(a.Address, m+".") {
					bad = append(bad, fmt.Sprintf("%s の stateful_protection.allow に %s が残っています", policyDeclFile, a.Address))
				}
			}
		}
	}

	for _, e := range decl.Plan.Baseline.Exceptions {
		if closingStatements[e.Policy] == e.Statement && e.Statement != "" {
			bad = append(bad, fmt.Sprintf("%s の organization_baseline.prod_without_preview に %s の %s が残っています", policyDeclFile, e.Policy, e.Statement))
		}
	}

	return bad, nil
}

// instanceProblems は、一時の module を Policy に見せる宣言が残っていれば返します。常に在るのは、state-backend の例の plan の分だけです。
func instanceProblems(t *tree, _ string) ([]string, error) {
	src, err := t.read(policyDeclFile)
	if err != nil {
		return nil, err
	}

	kids, _, err := children(src, "policy_plan", "state_backend", "instances")
	if err != nil {
		return nil, err
	}

	if !slices.ContainsFunc(kids, func(k span) bool { return k.key == exampleInstances }) {
		return nil, xerrors.Wrapf(errShape, "%s の state_backend.instances に %s がありません", policyDeclFile, exampleInstances)
	}

	var bad []string

	for _, k := range kids {
		if k.key != exampleInstances {
			bad = append(bad, fmt.Sprintf("%s の state_backend.instances に %s が残っています", policyDeclFile, k.key))
		}
	}

	return bad, nil
}

// branchProblems は、env のデプロイブランチの行と、足している途中の印を探します。
func branchProblems(t *tree, env string) ([]string, error) {
	src, err := t.read(branchesFile)
	if err != nil {
		return nil, err
	}

	var decl struct {
		Deploy []map[string]json.RawMessage `json:"deploy"`
	}
	if err := json.Unmarshal([]byte(src), &decl); err != nil {
		return nil, xerrors.Join(errShape, err)
	}

	// 管理アカウントの行は、どの木にも在る。
	if len(decl.Deploy) == 0 {
		return nil, xerrors.Wrapf(errShape, "%s に deploy の行がありません", branchesFile)
	}

	var bad, rows []string

	for _, row := range decl.Deploy {
		var name string
		if err := json.Unmarshal(row["env"], &name); err != nil {
			return nil, xerrors.Wrapf(errShape, "%s: env を読めない行が在ります: %v", branchesFile, err)
		}

		rows = append(rows, name)

		if _, ok := row[bringingUpKey]; ok {
			bad = append(bad, fmt.Sprintf("%s の %s の行に %s が残っています", branchesFile, name, bringingUpKey))
		}
	}

	if slices.Contains(rows, env) {
		bad = append(bad, fmt.Sprintf("%s に %s の行が既に在ります", branchesFile, env))
	}

	if env == promotionEnv {
		for _, before := range []string{"dev", "stg"} {
			if !slices.Contains(rows, before) {
				bad = append(bad, fmt.Sprintf("%s に、%s の先行になる %s の行がありません", branchesFile, env, before))
			}
		}
	}

	return bad, nil
}

// environmentProblems は、立ち上げの承認者の名指しと、env の environment の行を探します。
func environmentProblems(t *tree, env string) ([]string, error) {
	src, err := t.read(environmentsFile)
	if err != nil {
		return nil, err
	}

	named, err := bringup.NamedEnv([]byte(src))
	if err != nil {
		return nil, err
	}

	var bad []string

	if named != "" {
		bad = append(bad, fmt.Sprintf("%s の %s が %s を名指しています。その env の立ち上げを終えて外してから始めてください", environmentsFile, bringup.ReviewersKey, named))
	}

	names := make([]string, 0, len(environmentKinds))
	for _, k := range environmentKinds {
		names = append(names, env+"-"+k)
	}

	return appendRows(bad, src, environmentsFile, "name", names)
}

// fragmentProblems は、env の workflow と、検査と mock の plan の宣言の行を探します。
func fragmentProblems(t *tree, env string) ([]string, error) {
	var bad []string

	for _, k := range workflowKinds {
		if f := workflowDir + k + "-" + env + ".yaml"; t.tracked[f] {
			bad = append(bad, f+" が既に在ります")
		}
	}

	checks, err := t.read(checksFile)
	if err != nil {
		return nil, err
	}

	if bad, err = appendRows(bad, checks, checksFile, "plan_env", []string{env}, "checks"); err != nil {
		return nil, err
	}

	decl, err := t.read(policyDeclFile)
	if err != nil {
		return nil, err
	}

	return appendRows(bad, decl, policyDeclFile, "dir", rootDirs(env), "policy_plan", "env_mock_roots")
}

// appendRows は、path の指す array か object の行のうち、field の値が values のどれかであるものを bad に足します。行が
// 1つも無ければ errShape（どの宣言にも、管理アカウントの行が在る）。
func appendRows(bad []string, src, file, field string, values []string, path ...string) ([]string, error) {
	kids, _, err := children(src, path...)
	if err != nil {
		return nil, err
	}

	if len(kids) == 0 {
		return nil, xerrors.Wrapf(errShape, "%s の %s に行がありません", file, strings.Join(path, "."))
	}

	for _, k := range kids {
		v, ok, err := stringField(src[k.value:k.end], field)
		if err != nil {
			return nil, err
		}

		if ok && slices.Contains(values, v) {
			bad = append(bad, fmt.Sprintf("%s に、%s が %s の行が既に在ります", file, field, v))
		}
	}

	return bad, nil
}
