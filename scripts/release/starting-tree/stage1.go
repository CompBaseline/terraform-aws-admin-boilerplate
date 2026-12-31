package main

import (
	_ "embed"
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

// openSecurityText と openServiceText は、security と、dev・stg・prd の段1 の前に人が確かめることです。
var (
	//go:embed templates/stage1-security.txt
	openSecurityText string
	//go:embed templates/stage1-service.txt
	openServiceText string
)

var (
	errNotReady = xerrors.New("❌ この env の段を始められる木ではありません")

	// bootstrapLocals は、メンバーのアカウントへ入る provider が読む local。
	bootstrapLocals = []string{"bootstrap_session_kind", "bootstrap_role", "bootstrap_role_arns", "bootstrap_session_names", "member_break_glass_arns"}
	// closingStatements は、Prod のアカウントの立ち上げを閉じるときに、preview policy を経由せずに当てる文。鍵は policy の名前。
	closingStatements = map[string]string{"deny-enable-region": "DenyUnusedRegions", "deny-bootstrap-role": "DenyOrganizationAccountAccessRole"}
)

// runStage は、メンバーの env を1つ足す段の変更を作業ツリーに作ります。始める条件を満たさなければ、何も書きません。
func runStage(root string, git gitFunc, o stageOptions, w io.Writer) error {
	if o.stage < stageAccount || o.stage > stageTidy {
		return xerrors.Wrapf(errUsage, "段 %d はありません（段1 から段5 です）", o.stage)
	}

	if o.stage == stageAccount && o.env == cientry.LedgerEnv && o.confirmed {
		return xerrors.Wrapf(errUsage, "-confirmed は、%s では段2 から後で使います", cientry.LedgerEnv)
	}

	if o.seen != "" && o.stage != stageFoundation && o.stage != stageRoots {
		return xerrors.Wrap(errUsage, "-seen は段2 と段3 だけで使います")
	}

	if (o.issue != 0) != (o.stage == stageClose && o.env == promotionEnv) {
		return xerrors.Wrapf(errUsage, "-issue は、%s の段4 で要り、ほかでは使いません", promotionEnv)
	}

	if !slices.Contains(pendingenvs.Members(), o.env) {
		return xerrors.Wrapf(errUsage, "env %q はメンバーの env ではありません", o.env)
	}

	t, err := openTree(root, git)
	if err != nil {
		return err
	}

	// 段1 は完成の木を読まないが、見つからないことを段2 の前に知らせる。
	complete, err := findComplete(t, o.complete)
	if err != nil {
		return err
	}

	switch o.stage {
	case stageClose:
		err = readyToClose(t, o.env)
	case stageTidy:
		err = readyToTidy(t, o.env)
	default:
		err = ready(t, o.env, o.stage)
	}

	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(w, "完成の木: %s\n", complete)

	switch o.stage {
	case stageAccount:
		err = startAccount(t, o, w)
	case stageFoundation:
		err = layFoundation(t, o, complete, w)
	case stageRoots:
		err = placeRoots(t, o, complete, w)
	case stageClose:
		err = closeAccount(t, o, complete, w)
	case stageTidy:
		err = tidyAccount(t, o, complete, w)
	}

	if err != nil {
		return err
	}

	var left string

	if o.stage == stageTidy {
		if left, err = remainingStages(t); err != nil {
			return err
		}

		left += "\n"
	}

	t.report(w)

	if o.dry {
		_, _ = fmt.Fprint(w, "ℹ️ 計画だけを出しました。何も書いていません\n"+left)

		return nil
	}

	if err := t.write(); err != nil {
		return xerrors.Join(errWrite, err, xerrors.New(restoreFailed))
	}

	_, _ = fmt.Fprintf(w, "✅ %s の段%d の変更を作りました。%s\n%s", o.env, o.stage, restoreFailed, left)

	return nil
}

// メンバーの env を1つ足す段。
const (
	stageAccount    = 1 // アカウントを立ち上げに入れる
	stageFoundation = 2 // 土台とデプロイブランチの宣言
	stageRoots      = 3 // 2つの root と CI
	stageClose      = 4 // 立ち上げを閉じ、管理アカウントの state から手放す
	stageTidy       = 5 // 手放した後の片付けと、払い出しの開始
)

type stageOptions struct {
	env, complete, seen string
	// issue は、Prod のアカウントを閉じるときに、予告を通らない文の宣言に書く issue の番号。無ければ 0。
	stage, issue   int
	dry, confirmed bool
}

// startAccount は、env の段1 の変更を木の上で決めます。log-archive のほかは、前に済ませる監査の段の昇格を、人が確かめた後です。
func startAccount(t *tree, o stageOptions, w io.Writer) error {
	text := openServiceText

	switch o.env {
	case cientry.LedgerEnv:
		return openAccount(t, o.env)
	case securityEnv:
		text = openSecurityText
	}

	_, _ = fmt.Fprint(w, fill(text, map[string]string{"env": o.env}))

	if !o.confirmed && !o.dry {
		return errUnconfirmed
	}

	return openAccount(t, o.env)
}

// openAccount は、env のアカウントを立ち上げに入れます。立ち上げの中のアカウントには deny-bootstrap-role の SCP が付きません。
func openAccount(t *tree, env string) error {
	if err := t.edit(adminIdentity, func(s string) (string, error) { return setBootstrapping(s, env) }); err != nil {
		return err
	}

	if err := t.edit(adminImportsTest, func(s string) (string, error) {
		s, err := replaceOnce(s, closedCondition, openedCondition(env))
		if err != nil {
			return "", err
		}

		return replaceOnce(s, closedMessage, openedMessage(env))
	}); err != nil {
		return err
	}

	return t.edit(expectedPlanFile, func(s string) (string, error) {
		return replaceOnce(s, deniedBootstrap(env)+"\n", "")
	})
}

// openedCondition は、立ち上げの中のアカウントが env だけであることを見る、テストの条件です。
func openedCondition(env string) string {
	return strings.TrimSuffix(closedCondition, "[]") + fmt.Sprintf("[%q]", env)
}

// openedMessage は、[openedCondition] の assert の文です。
func openedMessage(env string) string {
	return fmt.Sprintf(`error_message = "管理アカウントの identity root が立ち上げに入れるのは %s だけです（ほかのメンバーアカウントは閉じたまま）。"`, env)
}

// deniedBootstrap は、env のアカウントに deny-bootstrap-role を付ける、期待値の行です。
func deniedBootstrap(env string) string {
	return fmt.Sprintf("add module.organization_baseline.module.organization.aws_organizations_policy_attachment.this[%q]", "deny-bootstrap-role/"+env)
}

func replaceOnce(src, from, to string) (string, error) {
	if n := strings.Count(src, from); n != 1 {
		return "", xerrors.Wrapf(errShape, "%q が %d 個です", strings.TrimSpace(from), n)
	}

	return strings.Replace(src, from, to, 1), nil
}

func setBootstrapping(src, env string) (string, error) {
	r, err := bootstrappingRange(src)
	if err != nil {
		return "", err
	}

	return src[:r.Start.Byte] + fmt.Sprintf("[%q]", env) + src[r.End.Byte:], nil
}

// bootstrappingRange は、organization_baseline の呼び出しの bootstrapping の位置を返します。値が、立ち上げの中の env の一覧 opened と
// 違えば errNotReady。
func bootstrappingRange(src string, opened ...string) (hcl.Range, error) {
	want := cty.EmptyTupleVal
	if len(opened) != 0 {
		vals := make([]cty.Value, 0, len(opened))
		for _, env := range opened {
			vals = append(vals, cty.StringVal(env))
		}

		want = cty.TupleVal(vals)
	}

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
		if diags.HasErrors() || !v.RawEquals(want) {
			return hcl.Range{}, xerrors.Wrapf(errNotReady, "%s の %s が %q ではありません。段1 の前なら前の env の、段5 の前ならその env の立ち上げを閉じ、段2 から段4 の前なら段1 を終えてください", adminIdentity, bootstrappingName, opened)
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

// ready は、env の段 stage を始められる木かを確かめます。始められなければ errNotReady で、足りないものをまとめて名指します。検査が
// 誤りを返したら（読めない宣言、違う bootstrapping）、そこで打ち切ります。
func ready(t *tree, env string, stage int) error {
	if err := openedAccounts(t, env, stage); err != nil {
		return err
	}

	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, t.root)
	if err != nil {
		return err
	}

	if !slices.Contains(envs.Unplaced, env) {
		return xerrors.Wrapf(errNotReady, "%s は、root の無い env として pending_envs に載っていません", env)
	}

	placed, bad := placedMembers(t, envs)
	bad = append(bad, orderProblems(env, placed)...)

	checks := []func(*tree, string) ([]string, error){leftovers, auditProblems, branchRowProblems, environmentRowProblems, fragmentProblems}

	switch stage {
	case stageAccount:
	case stageFoundation:
		checks = append(checks, openedProblems)
	case stageRoots:
		checks = append(foundationChecks(), auditProblems)
	}

	return allClear(t, env, bad, checks)
}

// allClear は、bad と checks の所見が1つも無いことを確かめます。在れば、まとめて名指して errNotReady。
func allClear(t *tree, env string, bad []string, checks []func(*tree, string) ([]string, error)) error {
	more, err := collect(t, env, checks)
	if err != nil {
		return err
	}

	if bad = append(bad, more...); len(bad) != 0 {
		return xerrors.Wrapf(errNotReady, "\n  - %s", strings.Join(bad, "\n  - "))
	}

	return nil
}

// collect は、checks の所見を順につなぎます。誤りを返した検査で打ち切ります。
func collect(t *tree, env string, checks []func(*tree, string) ([]string, error)) ([]string, error) {
	var bad []string

	for _, f := range checks {
		more, err := f(t, env)
		if err != nil {
			return nil, err
		}

		bad = append(bad, more...)
	}

	return bad, nil
}

// leftovers は、どの env の分かを問わず、メンバーの立ち上げの間だけ在るものが木に残っていれば返します。空なら残りは0。立ち上げの中の
// アカウントの一覧（bootstrapping）は見ません。段によって正しい値が違うので、呼ぶ側が bootstrappingRange で見ます。
func leftovers(t *tree, _ string) ([]string, error) {
	return collect(t, "", []func(*tree, string) ([]string, error){
		identityProblems, bootstrapProblems, importProblems, instanceProblems, policyProblems, branchMarkProblems, reviewerProblems,
	})
}

// openedAccounts は、立ち上げの中のアカウントが、段1 の前なら無く、段2 と段3 の前なら env だけであることを確かめます。
func openedAccounts(t *tree, env string, stage int) error {
	main, err := t.read(adminIdentity)
	if err != nil {
		return err
	}

	if stage == stageAccount {
		_, err = bootstrappingRange(main)
	} else {
		_, err = bootstrappingRange(main, env)
	}

	return err
}

// placedMembers は、root を2つとも持つメンバーの env と、root の有無が pending_envs と食い違う env の所見を返します。root は追跡して
// いる .tf で数えます。無視されるファイル（override.tf）だけのディレクトリは、root ではありません。
func placedMembers(t *tree, envs pendingenvs.Envs) ([]string, []string) {
	var placed, bad []string

	for _, env := range pendingenvs.Members() {
		pending := slices.Contains(envs.Pending, env)
		missing := slices.ContainsFunc(rootDirs(env), func(dir string) bool {
			return len(t.files(func(f string) bool { return path.Dir(f) == dir && strings.HasSuffix(f, ".tf") })) == 0
		})

		if !missing {
			placed = append(placed, env)

			if pending {
				bad = append(bad, env+" は root が在るのに pending_envs に残っています。立ち上げを終えて外してから始めてください")
			}
		} else if !pending {
			bad = append(bad, env+" は root がそろっていないのに、pending_envs に載っていません")
		}
	}

	return placed, bad
}

// orderProblems は、env を足す順に反するものを返します。log-archive は、ほかの env が記録を送る先。security は、dev・stg・prd の証跡を読む側。prd の昇格は、dev と stg の
// 両方のデプロイブランチを先行に持つ。
func orderProblems(env string, placed []string) []string {
	var need, bad []string

	if env != cientry.LedgerEnv {
		need = append(need, cientry.LedgerEnv)
	}

	if slices.Contains(serviceEnvs, env) {
		need = append(need, securityEnv)
	}

	if env == promotionEnv {
		need = append(need, predecessors...)
	}

	for _, n := range need {
		if !slices.Contains(placed, n) {
			bad = append(bad, fmt.Sprintf("%s より先に %s を置いてください", env, n))
		}
	}

	return bad
}

func identityProblems(t *tree, env string) ([]string, error) {
	bad, err := identityValueProblems(t, env)
	if err != nil {
		return nil, err
	}

	err = eachBlock(t, []string{path.Clean(adminIdentityDir)}, func(f string, b *hclsyntax.Block) {
		if left := leftover(b); left != "" {
			bad = append(bad, fmt.Sprintf("%s に、立ち上げの残りの %s が在ります", f, left))
		}
	})

	return bad, err
}

// identityValueProblems は、管理アカウントの identity root の、bootstrap の間だけ違う値が、終えた後の値でなければ返します。
func identityValueProblems(t *tree, _ string) ([]string, error) {
	var bad []string

	main, err := t.read(adminIdentity)
	if err != nil {
		return nil, err
	}

	for name, want := range map[string]cty.Value{"identity_center_enabled": cty.True, executorKey: cty.NullVal(cty.DynamicPseudoType)} {
		if _, err := setLocal(main, name, want, ""); err != nil {
			bad = append(bad, fmt.Sprintf("%s の local.%s が、bootstrap を終えた後の値ではありません", adminIdentity, name))
		}
	}

	slices.Sort(bad)

	return bad, nil
}

// eachBlock は、dirs の直下の .tf の、最上位の block を順に渡します。
func eachBlock(t *tree, dirs []string, visit func(string, *hclsyntax.Block)) error {
	for _, f := range t.files(func(f string) bool { return strings.HasSuffix(f, ".tf") && slices.Contains(dirs, path.Dir(f)) }) {
		src, err := t.read(f)
		if err != nil {
			return err
		}

		body, err := parseBody(src, f)
		if err != nil {
			return err
		}

		for _, b := range body.Blocks {
			visit(f, b)
		}
	}

	return nil
}

// leftover は、b が立ち上げの間だけ置くブロック（メンバーの env の一時の module と provider、手放す removed）なら、その名前を返します。
func leftover(b *hclsyntax.Block) string {
	members := pendingenvs.Members()
	modules, aliases := make([]string, 0, 2*len(members)), make([]string, 0, 2*len(members))

	for _, env := range members {
		modules = append(modules, temporaryModules(env)...)
		// 段2 は env の名前のまま置く。人が識別子の形で書いたものも残りとみなす。
		aliases = append(aliases, env, identifier(env))
	}

	switch b.Type {
	case "removed":
		return "removed"
	case "module":
		if len(b.Labels) == 1 && slices.Contains(modules, "module."+b.Labels[0]) {
			return "module." + b.Labels[0]
		}
	case "provider":
		a, ok := b.Body.Attributes["alias"]
		if !ok {
			return ""
		}

		v, diags := a.Expr.Value(nil)
		if i := slices.IndexFunc(aliases, func(n string) bool { return !diags.HasErrors() && v.RawEquals(cty.StringVal(n)) }); i >= 0 {
			return "provider の alias " + aliases[i]
		}
	}

	return ""
}

// temporaryModules は、立ち上げの間だけ管理アカウントの identity root に置く、env の module のアドレスです。
func temporaryModules(env string) []string {
	name := identifier(env)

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

	err := eachBlock(t, []string{path.Clean(adminIdentityDir)}, func(f string, b *hclsyntax.Block) {
		if b.Type == "data" && len(b.Labels) == 2 && b.Labels[0] == bootstrapSessionData {
			bad = append(bad, fmt.Sprintf("%s に data.%s.%s が残っています", f, b.Labels[0], b.Labels[1]))
		}

		for _, name := range bootstrapLocals {
			if _, ok := b.Body.Attributes[name]; ok && b.Type == "locals" {
				bad = append(bad, fmt.Sprintf("%s に local.%s が残っています", f, name))
			}
		}
	})

	return bad, err
}

// importProblems は、取り込みの切り替えを戻していないメンバーの identity root を返します（RT403）。
func importProblems(t *tree, _ string) ([]string, error) {
	var bad []string

	dirs := make([]string, 0, len(pendingenvs.Members()))
	for _, env := range pendingenvs.Members() {
		dirs = append(dirs, "env/"+env+"/identity")
	}

	err := eachBlock(t, dirs, func(f string, b *hclsyntax.Block) {
		if b.Type != "variable" || !slices.Equal(b.Labels, []string{importSwitch}) {
			return
		}

		a, ok := b.Body.Attributes["default"]
		if !ok {
			bad = append(bad, fmt.Sprintf("%s の variable %s に default がありません", f, importSwitch))

			return
		}

		if v, diags := a.Expr.Value(nil); diags.HasErrors() || !v.RawEquals(cty.False) {
			bad = append(bad, fmt.Sprintf("%s の variable %s の default が false ではありません", f, importSwitch))
		}
	})

	return bad, err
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

	if !slices.ContainsFunc(kids, func(k span) bool {
		var rows []json.RawMessage

		return k.key == exampleInstances && json.Unmarshal([]byte(src[k.value:k.end]), &rows) == nil && len(rows) != 0
	}) {
		return nil, xerrors.Wrapf(errShape, "%s の state_backend.instances に、%s の空でない配列がありません", policyDeclFile, exampleInstances)
	}

	var bad []string

	for _, k := range kids {
		if k.key != exampleInstances {
			bad = append(bad, fmt.Sprintf("%s の state_backend.instances に %s が残っています", policyDeclFile, k.key))
		}
	}

	return bad, nil
}

// deployRows は、デプロイブランチの宣言の行を返します。行が無ければ errShape（管理アカウントの行は、どの木にも在る）。
func deployRows(t *tree) ([]map[string]json.RawMessage, []string, error) {
	src, err := t.read(branchesFile)
	if err != nil {
		return nil, nil, err
	}

	var decl struct {
		Deploy []map[string]json.RawMessage `json:"deploy"`
	}
	if err := json.Unmarshal([]byte(src), &decl); err != nil {
		return nil, nil, xerrors.Join(errShape, err)
	}

	if len(decl.Deploy) == 0 {
		return nil, nil, xerrors.Wrapf(errShape, "%s に deploy の行がありません", branchesFile)
	}

	names := make([]string, 0, len(decl.Deploy))

	for _, row := range decl.Deploy {
		var name string
		if err := json.Unmarshal(row["env"], &name); err != nil {
			return nil, nil, xerrors.Wrapf(errShape, "%s: env を読めない行が在ります: %v", branchesFile, err)
		}

		names = append(names, name)
	}

	return decl.Deploy, names, nil
}

// branchMarkProblems は、立ち上げ中の印が残るデプロイブランチの行を返します。
func branchMarkProblems(t *tree, _ string) ([]string, error) {
	rows, names, err := deployRows(t)
	if err != nil {
		return nil, err
	}

	var bad []string

	for i, row := range rows {
		if _, ok := row[bringingUpKey]; ok {
			bad = append(bad, fmt.Sprintf("%s の %s の行に %s が残っています", branchesFile, names[i], bringingUpKey))
		}
	}

	return bad, nil
}

// branchRowProblems は、env のデプロイブランチの行がもう在るか、prd の先行の行が無ければ返します。
func branchRowProblems(t *tree, env string) ([]string, error) {
	_, names, err := deployRows(t)
	if err != nil {
		return nil, err
	}

	var bad []string

	if slices.Contains(names, env) {
		bad = append(bad, fmt.Sprintf("%s に %s の行が既に在ります", branchesFile, env))
	}

	if env == promotionEnv {
		for _, before := range predecessors {
			if !slices.Contains(names, before) {
				bad = append(bad, fmt.Sprintf("%s に、%s の先行になる %s の行がありません", branchesFile, env, before))
			}
		}
	}

	return bad, nil
}

// reviewerProblems は、立ち上げ中の承認者が env を名指していれば返します。
func reviewerProblems(t *tree, _ string) ([]string, error) {
	src, err := t.read(environmentsFile)
	if err != nil {
		return nil, err
	}

	named, err := bringup.NamedEnv([]byte(src))
	if err != nil || named == "" {
		return nil, err
	}

	return []string{fmt.Sprintf("%s の %s が %s を名指しています。その env の立ち上げを終えて外してから始めてください", environmentsFile, bringup.ReviewersKey, named)}, nil
}

// environmentRowProblems は、env の environment の行がもう在れば返します。
func environmentRowProblems(t *tree, env string) ([]string, error) {
	src, err := t.read(environmentsFile)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(environmentKinds))
	for _, k := range environmentKinds {
		names = append(names, env+"-"+k)
	}

	return appendRows(nil, src, environmentsFile, "name", names)
}

func fragmentProblems(t *tree, env string) ([]string, error) {
	return placedFragments(t, env, workflowFiles(env))
}

// placedFragments は、env の workflow のうち workflows のものと、root を置くときに足す宣言の行が、もう在れば返します。
func placedFragments(t *tree, env string, workflows []string) ([]string, error) {
	var bad []string

	for _, f := range workflows {
		if t.tracked[f] {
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
