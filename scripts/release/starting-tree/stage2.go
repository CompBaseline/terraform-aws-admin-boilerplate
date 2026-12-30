package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/egressdecl"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

const (
	adminProvidersFile   = adminIdentityDir + "providers.tf"
	adminPolicyInputTest = adminIdentityDir + "tests/policy-input.tftest.hcl"
)

var errUnconfirmed = xerrors.New("❌ 上の項目は木から確かめられません。すべて確かめた後に CONFIRMED=1 を付けてください。何も書いていません")

// layFoundation は、env の段2 の変更を木の上で決めます。env のアカウントに土台を作る一時の module を管理アカウントの identity root へ
// 足し、デプロイブランチの宣言を、root の無い間の形で戻します。
func layFoundation(t *tree, o stageOptions, complete string, w io.Writer) error {
	branches, err := completeFile(t, complete, branchesFile)
	if err != nil {
		return err
	}

	names, err := branchNames(branches, []string{o.env})
	if err != nil {
		return err
	}

	unconfirmed(w, o.env, names[0])

	if !o.confirmed && !o.dry {
		return errUnconfirmed
	}

	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, t.root)
	if err != nil {
		return err
	}

	placed, _ := placedMembers(t, envs)
	if err := checkPeers(t, complete, o.seen, append([]string{managementEnv}, placed...)); err != nil {
		return err
	}

	if o.seen != "" {
		_, _ = fmt.Fprintf(w, "先に在る env のファイルの変更は、%s まで見終えたものとして扱います\n", o.seen)
	}

	if err := placeModules(t, complete, o.env); err != nil {
		return err
	}

	return placeDelivery(t, complete, o.env, names[0])
}

// unconfirmed は、段2 の前に人が確かめる、木からは分からない条件を並べます。
func unconfirmed(w io.Writer, env, branch string) {
	_, _ = fmt.Fprintf(w, `段2 の前に確かめること:
  1. 段1 の変更を昇格し、apply が成功している
  2. %[1]s のアカウントが在り、break-glass の role で入れる
  3. 読み取りの role の StackSet が CURRENT である: make setup-organization-baseline-stack-instances-check
  4. デプロイブランチ %[2]s が、まだ無い。1つ目が成功し、2つ目が 404 になる:
       gh api 'repos/{owner}/{repo}' --jq .full_name
       gh api 'repos/{owner}/{repo}/git/ref/heads/%[2]s'
⚠️ この変更は、まだ実際の組織に当てられません。退役中の鍵の ARN（output_key_arn）を、作った元の組織の鍵の ID から組むので、新しいアカウントに無い鍵を指します
`, env, branch)
}

// completeFile は、完成の木の file の中身です。
func completeFile(t *tree, complete, file string) (string, error) {
	return t.git("show", complete+":"+file)
}

// placeModules は、env のアカウントへ入る provider と、そこに土台を作る一時の module、そのテストと期待値、Policy に見せる行を足します。
func placeModules(t *tree, complete, env string) error {
	dir := "env/" + env + "/identity/"

	member, err := completeFile(t, complete, dir+"main.tf")
	if err != nil {
		return err
	}

	imports, err := completeFile(t, complete, dir+"imports.tf")
	if err != nil {
		return err
	}

	project, region, err := adminNames(t)
	if err != nil {
		return err
	}

	closed, err := t.read(adminImportsTest)
	if err != nil {
		return err
	}

	ids, err := mockIDs(closed, env)
	if err != nil {
		return err
	}

	mock := func(s string) (string, error) { return addMemberMock(s, region, env, ids) }

	for _, e := range []struct {
		file string
		edit func(string) (string, error)
	}{
		{adminProvidersFile, func(s string) (string, error) { return addMemberProvider(s, project, env) }},
		{adminIdentity, func(s string) (string, error) { return addTemporaryModules(s, member, env) }},
		{adminImportsTest, func(s string) (string, error) { return openMockedOutput(s, env) }},
		{adminImportsTest, mock},
		{adminPolicyInputTest, mock},
		{policyDeclFile, func(s string) (string, error) { return addPlanInstances(s, env) }},
	} {
		if err := t.edit(e.file, e.edit); err != nil {
			return err
		}
	}

	mocked, err := t.read(adminImportsTest)
	if err != nil {
		return err
	}

	test, err := memberProvidersTest(mocked, project, env)
	if err != nil {
		return err
	}

	if err := t.create(bootstrapProvidersTest, test); err != nil {
		return err
	}

	expected, err := expectedPlan(member+"\n"+imports, env)
	if err != nil {
		return err
	}

	return t.create(bootstrappingPlanFile, expected)
}

// adminNames は、管理アカウントの identity root から、名前の接頭辞と、既定の provider のリージョンの式を読みます。
func adminNames(t *tree) (project, region string, err error) {
	src, err := t.read(adminIdentity)
	if err != nil {
		return "", "", err
	}

	r, err := readSource(src)
	if err != nil {
		return "", "", err
	}

	m, err := r.module(stateBackend)
	if err != nil {
		return "", "", err
	}

	a, ok := m.Body.Attributes["project"]
	if !ok {
		return "", "", xerrors.Wrapf(errShape, "%s の %s に project がありません", adminIdentity, stateBackend)
	}

	quoted, err := r.constant(a.Expr)
	if err != nil {
		return "", "", err
	}

	if src, err = t.read(adminProvidersFile); err != nil {
		return "", "", err
	}

	if r, err = readSource(src); err != nil {
		return "", "", err
	}

	region, err = r.defaultRegion()

	return strings.Trim(quoted, `"`), region, err
}

// placeDelivery は、env のデプロイブランチの宣言・ruleset・environment と、そこへ入る Pull Request の workflow を戻します。
func placeDelivery(t *tree, complete, env, branch string) error {
	for _, e := range []struct {
		file  string
		place func(src, complete, env string) (string, error)
	}{{branchesFile, placeBranch}, {environmentsFile, placeEnvironments}, {egressdecl.File, placeGateEgress}} {
		from, err := completeFile(t, complete, e.file)
		if err != nil {
			return err
		}

		if err := t.edit(e.file, func(s string) (string, error) { return e.place(s, from, env) }); err != nil {
			return err
		}
	}

	ruleset := rulesetDir + branch + ".json"

	body, err := completeFile(t, complete, ruleset)
	if err != nil {
		return err
	}

	if err := t.create(ruleset, body); err != nil {
		return err
	}

	gate, err := completeFile(t, complete, workflowDir+gateFile(env))
	if err != nil {
		return err
	}

	if gate, err = placeholderGate(gate, env); err != nil {
		return err
	}

	return t.create(workflowDir+gateFile(env), gate)
}

// asserted は、run accountsRun の assert のうち、condition の行が line と同じものの数です。コメントの中の行は数えません。
func (r rootSource) asserted(line string) (int, error) {
	run, err := one(r.body.Blocks, "run "+accountsRun, func(b *hclsyntax.Block) bool {
		return b.Type == "run" && slices.Equal(b.Labels, []string{accountsRun})
	})
	if err != nil {
		return 0, err
	}

	_, want, _ := strings.Cut(line, "= ")
	n := 0

	for _, b := range run.Body.Blocks {
		if a := b.Body.Attributes["condition"]; b.Type == "assert" && a != nil && r.text(a.Expr) == want {
			n++
		}
	}

	return n, nil
}

// openedProblems は、env のアカウントを立ち上げに入れる段1 の変更のうち、木に無いものを返します。
func openedProblems(t *tree, env string) ([]string, error) {
	var bad []string

	imports, err := t.read(adminImportsTest)
	if err != nil {
		return nil, err
	}

	r, err := readSource(imports)
	if err != nil {
		return nil, err
	}

	n, err := r.asserted(openedCondition(env))
	if err != nil {
		return nil, err
	}

	if n != 1 {
		bad = append(bad, fmt.Sprintf("%s が、立ち上げの中のアカウントを %s だけと見ていません。段1 を先に終えてください", adminImportsTest, env))
	}

	expected, err := t.read(expectedPlanFile)
	if err != nil {
		return nil, err
	}

	if slices.Contains(strings.Split(expected, "\n"), deniedBootstrap(env)) {
		bad = append(bad, fmt.Sprintf("%s に %s の deny-bootstrap-role が残っています。段1 を先に終えてください", expectedPlanFile, env))
	}

	return bad, nil
}
