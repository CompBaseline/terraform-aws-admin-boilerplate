package main

import (
	_ "embed"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/cientry"
	"scripts/lib/egressdecl"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

//go:embed templates/stage3-unconfirmed.txt
var rootsUnconfirmedText string

// securityRootsText は、security の段3 の前にだけ足す文です。
//
//go:embed templates/stage3-security.txt
var securityRootsText string

// placeRoots は、env の段3 の変更を木の上で決めます。env の2つの root を、土台を取り込み、払い出しを始めていない形で置き、その root を動かす
// CI を戻します。
func placeRoots(t *tree, o stageOptions, complete string, w io.Writer) error {
	branches, err := t.read(branchesFile)
	if err != nil {
		return err
	}

	names, err := branchNames(branches, []string{o.env})
	if err != nil {
		return err
	}

	_, _ = fmt.Fprint(w, fill(rootsUnconfirmedText, map[string]string{"env": o.env, "branch": names[0]}))
	warnRetiringKey(w) // sample:line

	if o.env == securityEnv {
		_, _ = fmt.Fprint(w, securityRootsText)
	}

	if !o.confirmed && !o.dry {
		return errUnconfirmed
	}

	if err := checkRootPeers(t, o, complete, w); err != nil {
		return err
	}

	if err := placeRootFiles(t, complete, o.env); err != nil {
		return err
	}

	if err := placeWorkflows(t, complete, o.env); err != nil {
		return err
	}

	// egress の宣言は、置いた root の使う型から決まるので、外した後に決める。
	if o.env == cientry.LedgerEnv {
		if err := withholdAudit(t, func(file string) (string, error) { return completeFile(t, complete, file) }, auditGroups); err != nil {
			return err
		}
	}

	return placeRootDeclarations(t, complete, o.env)
}

// checkRootPeers は、root と workflow を丸ごと写す前に、先に在る env の同じ種類のファイルが、元から変わっていないことを確かめます。
func checkRootPeers(t *tree, o stageOptions, complete string, w io.Writer) error {
	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, t.root)
	if err != nil {
		return err
	}

	placed, _ := placedMembers(t, envs)
	if len(placed) == 0 {
		_, _ = fmt.Fprintf(w, "ℹ️ 先に在るメンバーの env が無いので、%s の root は、ほかの env と比べていません。管理アカウントの root に入れた変更が %s にも要るかは、人が見てください\n", o.env, o.env)
	}

	if err := checkSeen(t, o.seen); err != nil {
		return err
	}

	files, err := rootPeers(t, complete, o.seen, placed)
	if err != nil {
		return err
	}

	if o.seen != "" {
		_, _ = fmt.Fprintf(w, "先に在る env のファイルの変更は、%s まで見終えたものとして扱います\n", o.seen)
	}

	return comparePeers(t, files, complete, o.seen)
}

// completeEntries は、完成の木の dir の下のファイルを返します。通常のファイルでないものが在れば errShape。
func completeEntries(t *tree, complete, dir string) ([]string, error) {
	out, err := t.git("ls-tree", "-r", "-z", complete, "--", dir)
	if err != nil {
		return nil, err
	}

	var files []string

	for _, e := range split0(out) {
		meta, file, ok := strings.Cut(e, "\t")
		if !ok || !strings.HasPrefix(meta, "100644 blob ") {
			return nil, xerrors.Wrapf(errShape, "完成の木の %q は、写せる通常のファイルではありません", e)
		}

		files = append(files, file)
	}

	if len(files) == 0 {
		return nil, xerrors.Wrapf(errShape, "完成の木の %s にファイルがありません", dir)
	}

	return files, nil
}

func placeRootFiles(t *tree, complete, env string) error {
	files, err := completeEntries(t, complete, "env/"+env+"/")
	if err != nil {
		return err
	}

	for _, dir := range rootDirs(env) {
		if !slices.ContainsFunc(files, func(f string) bool { return path.Dir(f) == dir && strings.HasSuffix(f, ".tf") }) {
			return xerrors.Wrapf(errShape, "完成の木の %s に root がありません", dir)
		}
	}

	for _, f := range files {
		body, err := completeFile(t, complete, f)
		if err != nil {
			return err
		}

		if err := t.create(f, body); err != nil {
			return err
		}
	}

	if err := ownRoot(t, env); err != nil {
		return err
	}

	if err := withholdRoot(t, complete, env); err != nil {
		return err
	}

	dir := identityRoot(env)

	if err := t.edit(dir+"imports.tf", func(s string) (string, error) { return setDefault(s, importSwitch, cty.False, "true") }); err != nil {
		return err
	}

	if env != cientry.LedgerEnv {
		if err := t.edit(dir+rootMain, func(s string) (string, error) { return setLocal(s, ledgerLookupName, cty.True, "false") }); err != nil {
			return err
		}
	}

	return trustCurrent(t, dir+rootMain)
}

// ownRoot は、写した identity root が env のものであり、記録の鍵を引くかを local だけで決めることを確かめます。違えば、別の env の名前で資源を作るか、
// local を止めても鍵を引いたままの root になります。
func ownRoot(t *tree, env string) error {
	file := identityRoot(env) + rootMain

	src, err := t.read(file)
	if err != nil {
		return err
	}

	r, err := readSource(src)
	if err != nil {
		return err
	}

	own, err := r.local("env")
	if err != nil {
		return err
	}

	values := map[string]string{"local.env": r.text(own)}

	for _, name := range []string{stateBackend, deploymentIdentity} {
		b, err := r.module(name)
		if err != nil {
			return err
		}

		values["module."+name+" の env"] = ""

		if a := b.Body.Attributes["env"]; a != nil {
			if values["module."+name+" の env"], err = r.constant(a.Expr); err != nil {
				return err
			}
		}

		lookup := b.Body.Attributes[ledgerLookupName]
		if name == deploymentIdentity && env != cientry.LedgerEnv && (lookup == nil || r.text(lookup.Expr) != "local."+ledgerLookupName) {
			return xerrors.Wrapf(errShape, "%s の module.%s の %s が、同じ名前の local を読んでいません", file, name, ledgerLookupName)
		}
	}

	for _, at := range slices.Sorted(maps.Keys(values)) {
		if values[at] != `"`+env+`"` {
			return xerrors.Wrapf(errShape, "%s の %s が %q ではありません: %s", file, at, env, values[at])
		}
	}

	return nil
}

// withholdRoot は、置いた identity root を、払い出しを始めていない形にします。
func withholdRoot(t *tree, complete, env string) error {
	dir := identityRoot(env)
	files := rootFiles{}

	for _, f := range []string{rootMain, rootImportsTest, rootPolicyInput} {
		body, err := t.read(dir + f)
		if err != nil {
			return err
		}

		files[f] = body
	}

	sample, err := completeFile(t, complete, identityRoot(cientry.LedgerEnv)+rootImportsTest)
	if err != nil {
		return err
	}

	absent, err := absentRun(sample, cientry.LedgerEnv, env)
	if err != nil {
		return err
	}

	off, err := withhold(files, absent, env)
	if err != nil {
		return err
	}

	for f, body := range off {
		if body == files[f] {
			continue
		}

		if err := t.edit(dir+f, func(string) (string, error) { return body, nil }); err != nil {
			return err
		}
	}

	// 往復の確かめは、変える3つのファイルしか見ない。
	for _, f := range t.files(func(f string) bool { return strings.HasSuffix(f, ".tf") && path.Dir(f)+"/" == dir }) {
		body, err := t.read(f)
		if err != nil {
			return err
		}

		left, err := provisionedNamesIn(body)
		if err != nil {
			return xerrors.Wrap(err, f)
		}

		if len(left) != 0 {
			return xerrors.Wrapf(errShape, "%s に、払い出しの %v が残っています", f, left)
		}
	}

	return nil
}

// trustCurrent は、置いた root の deployment-identity が信頼する管理のリポジトリを、いまの管理アカウントの値にします。完成の木の値を残すと、
// 別のリポジトリを信頼する role になります。
func trustCurrent(t *tree, file string) error {
	admin, err := t.read(adminIdentity)
	if err != nil {
		return err
	}

	current, err := readSource(admin)
	if err != nil {
		return err
	}

	repository, err := current.repository(deploymentIdentity)
	if err != nil {
		return err
	}

	src, err := t.read(file)
	if err != nil {
		return err
	}

	placed, err := readSource(src)
	if err != nil {
		return err
	}

	was, err := placed.repository(deploymentIdentity)
	if err != nil {
		return err
	}

	if was == repository {
		return nil
	}

	b, err := placed.module(deploymentIdentity)
	if err != nil {
		return err
	}

	at := b.Body.Attributes["github"].Expr.Range()

	return t.edit(file, func(s string) (string, error) { return s[:at.Start.Byte] + repository + s[at.End.Byte:], nil })
}

// setDefault は、variable name の、値が from の default を、字面 to に替えます。
func setDefault(src, name string, from cty.Value, to string) (string, error) {
	r, err := readSource(src)
	if err != nil {
		return "", err
	}

	b, err := one(r.body.Blocks, "variable "+name, func(b *hclsyntax.Block) bool { return b.Type == "variable" && slices.Equal(b.Labels, []string{name}) })
	if err != nil {
		return "", err
	}

	a := b.Body.Attributes["default"]
	if a == nil {
		return "", xerrors.Wrapf(errShape, "variable %s に default がありません", name)
	}

	if v, diags := a.Expr.Value(nil); diags.HasErrors() || !v.RawEquals(from) {
		return "", xerrors.Wrapf(errShape, "variable %s の default が、替える前の値ではありません", name)
	}

	return src[:a.Expr.Range().Start.Byte] + to + src[a.Expr.Range().End.Byte:], nil
}

// placeWorkflows は、env の workflow を完成の木から置きます。デプロイブランチの検査は、段2 が置いた仮の形を完成の形に替えます。
func placeWorkflows(t *tree, complete, env string) error {
	files, err := completeEntries(t, complete, workflowDir)
	if err != nil {
		return err
	}

	if err := knownWorkflows(files, []string{env}); err != nil {
		return err
	}

	for _, f := range workflowFiles(env) {
		body, err := completeFile(t, complete, f)
		if err != nil {
			return err
		}

		if f != workflowDir+gateFile(env) {
			if err := t.create(f, body); err != nil {
				return err
			}

			continue
		}

		if err := t.edit(f, func(s string) (string, error) { return body, samePlaceholder(s, body, env) }); err != nil {
			return err
		}
	}

	return nil
}

// samePlaceholder は、src が、完成の形 complete から作った仮の形と、作り直しで変わる所を除いて同じであることを確かめます。
func samePlaceholder(src, complete, env string) error {
	want, err := placeholderGate(complete, env)
	if err != nil {
		return err
	}

	if want, err = plainWorkflow(want); err != nil {
		return err
	}

	got, err := plainWorkflow(src)
	if err != nil {
		return err
	}

	if got != want {
		return xerrors.Wrapf(errNotReady, "%s が、段2 の置いた仮の形ではありません", gateFile(env))
	}

	return nil
}

// placeRootDeclarations は、env の2つの root と workflow を指す行を、宣言と、env をまたぐ workflow へ戻します。
func placeRootDeclarations(t *tree, complete, env string) error {
	for _, e := range []struct {
		file  string
		place func(src, complete, env string) (string, error)
	}{
		{checksFile, func(s, c, env string) (string, error) { return placeRows(s, c, "plan_env", []string{env}, "checks") }},
		{policyDeclFile, placeMockRoots},
		{driftFile, func(s, c, env string) (string, error) { return placeJobs(s, c, driftJobs([]string{env})) }},
		{planGateFile, func(s, c, env string) (string, error) { return placeJobs(s, c, planGateJobs([]string{env})) }},
		{makeFile, placeMakeTargets},
		{channelsFile, placeChannels},
	} {
		from, err := completeFile(t, complete, e.file)
		if err != nil {
			return err
		}

		if err := t.edit(e.file, func(s string) (string, error) { return e.place(s, from, env) }); err != nil {
			return err
		}
	}

	return placeRootEgress(t, complete, env)
}

// placeMockRoots は、Policy に掛ける mock の plan の一覧へ、env の root の行を差し込みます。workload root の行は、完成の木に在るときだけ。
func placeMockRoots(src, complete, env string) (string, error) {
	where := []string{"policy_plan", "env_mock_roots"}

	rows, _, err := children(complete, where...)
	if err != nil {
		return "", err
	}

	ids, err := rowIDs(complete, "dir", rows)
	if err != nil {
		return "", err
	}

	dirs := []string{"env/" + env + "/identity"}
	if slices.Contains(ids, "env/"+env) {
		dirs = append(dirs, "env/"+env)
	}

	return placeRows(src, complete, "dir", dirs, where...)
}

// placeRootEgress は、env の root と job の表と、その root が使う型の表を、egress の宣言へ戻します。使う型は、置いた root から読みます。
func placeRootEgress(t *tree, complete, env string) error {
	before, err := t.read(egressdecl.File)
	if err != nil {
		return err
	}

	from, err := completeFile(t, complete, egressdecl.File)
	if err != nil {
		return err
	}

	all, types, err := placeEnvEgress(before, from, env)
	if err != nil {
		return err
	}

	if err := t.edit(egressdecl.File, func(string) (string, error) { return all, nil }); err != nil {
		return err
	}

	used, err := usedTypes(t, []string{env})
	if err != nil {
		return err
	}

	var need, idle []string

	for _, name := range types {
		if slices.ContainsFunc(rootDirs(env), func(dir string) bool { return slices.Contains(used[dir], name) }) {
			need = append(need, name)
		} else {
			idle = append(idle, name)
		}
	}

	if err := undoneEgress(before, dropTypes(all, idle), env, need); err != nil {
		return err
	}

	if len(idle) == 0 {
		return nil
	}

	return t.edit(egressdecl.File, func(s string) (string, error) { return dropTypes(s, idle), nil })
}
