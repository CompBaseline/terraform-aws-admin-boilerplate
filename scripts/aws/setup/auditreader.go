package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"scripts/lib/xerrors"
)

const (
	auditReaderInput = "audit_reader_account_id"
	// auditReaderRoleLocal は、audit-evidence の、調査用の role の ARN を組む local。
	auditReaderRoleLocal = "audit_reader_role_arn"
	// auditKeyModule は、audit-evidence の、証跡の鍵を置く module。
	auditKeyModule = "archive_key"
	// auditKeyReaders は、modules/kms の users の項目と、それを文の材料へ直す local の名前。
	auditKeyReaders = "cross_account_s3_readers"
	kmsPolicyFile   = "policy.tf"

	policyNotPrincipal = "NotPrincipal"
)

// auditReaderDecl は、調査用の role を名指す文を組む宣言。env は、読み手のアカウントを引くアカウントの ID の対応表の env。
type auditReaderDecl struct {
	env    string
	main   *hclsyntax.Body
	bucket *hclsyntax.Body
	key    *hclsyntax.Body
}

// policyDoc は、policy の文を normalizePolicy で揃えたもの。
type policyDoc []map[string]any

// readAuditReaderDecl は、-usecase の workload root の module "audit_evidence" と、その source の main.tf・保管庫の
// Bucket Policy・証跡の鍵の module の Key Policy を読む。読み手を渡していなければ errPrecondition、読み手が
// local.account_ids["<env>"] の形でなければ errDeclShape。
func readAuditReaderDecl(o options) (auditReaderDecl, error) {
	root, err := parseFile(o.readFile, path.Join(o.usecase, auditRootFile))
	if err != nil {
		return auditReaderDecl{}, err
	}

	module, err := singleModule(root, auditModule)
	if err != nil {
		return auditReaderDecl{}, err
	}

	project, err := literalString(module.Body.Attributes["project"])
	if err != nil {
		return auditReaderDecl{}, err
	}

	if project != o.project {
		return auditReaderDecl{}, xerrors.Wrap(errDeclShape, moduleSubject+auditModule+" の project が -project と違います")
	}

	reader := module.Body.Attributes[auditReaderInput]

	passed, err := passesAuditReader(reader)
	if err != nil {
		return auditReaderDecl{}, err
	}

	if !passed {
		return auditReaderDecl{}, xerrors.Wrap(errPrecondition, moduleSubject+auditModule+" に "+auditReaderInput+" を渡していません。読み手を足した変更の昇格の後に打ってください")
	}

	env, ok := accountIDsLocalEnv(reader.Expr)
	if !ok {
		return auditReaderDecl{}, xerrors.Wrap(errDeclShape, moduleSubject+auditModule+" の "+auditReaderInput+` が local.account_ids["<env>"] の形ではありません`)
	}

	source, err := literalString(module.Body.Attributes["source"])
	if err != nil {
		return auditReaderDecl{}, err
	}

	dir := path.Join(o.usecase, source)
	d := auditReaderDecl{env: env}

	if d.main, err = parseFile(o.readFile, path.Join(dir, auditRootFile)); err != nil {
		return auditReaderDecl{}, err
	}

	if d.bucket, err = parseFile(o.readFile, path.Join(dir, auditPolicyFile)); err != nil {
		return auditReaderDecl{}, err
	}

	keyModule, err := singleModule(d.main, auditKeyModule)
	if err != nil {
		return auditReaderDecl{}, err
	}

	keySource, err := literalString(keyModule.Body.Attributes["source"])
	if err != nil {
		return auditReaderDecl{}, err
	}

	if d.key, err = parseFile(o.readFile, path.Join(dir, keySource, kmsPolicyFile)); err != nil {
		return auditReaderDecl{}, err
	}

	if !allowsOnly(d.key) {
		return auditReaderDecl{}, xerrors.Wrap(errDeclShape, "鍵の module の "+kmsPolicyFile+" に、Effect が字面の Allow でない文が在ります。この入口は、宣言に Deny が無いものとして実物の Deny を NG にします")
	}

	return d, nil
}

// allowsOnly は、body の object の式の Effect が、どれも字面の "Allow" であること。文に使われない object も数える（余分に
// 止まるのは安全の側）。
func allowsOnly(body *hclsyntax.Body) bool {
	only := true

	_ = hclsyntax.VisitAll(body, func(node hclsyntax.Node) hcl.Diagnostics {
		if obj, ok := node.(*hclsyntax.ObjectConsExpr); ok {
			for _, item := range obj.Items {
				if objectKey(item.KeyExpr) == "Effect" && literalText(item.ValueExpr) != "Allow" {
					only = false
				}
			}
		}

		return nil
	})

	return only
}

// statements は、宣言の式そのものを、読み手のアカウント readerID と保管庫の ARN で評価した、Bucket Policy と Key Policy の
// 調査用の role の文。文の写しを持たないので、宣言を変えれば期待も変わる。式を評価できないか、文が調査用の role の
// ほかの主体を名指せば errDeclShape。
func (d auditReaderDecl) statements(project, region, readerID, bucketARN string, la auditCaller) (bucket, key policyDoc, err error) {
	role, err := singleLocal(d.main, auditReaderRoleLocal)
	if err != nil {
		return nil, nil, err
	}

	arn, err := evalDecl(role.Expr, auditReaderRoleLocal, map[string]cty.Value{
		"var":  cty.ObjectVal(map[string]cty.Value{auditReaderInput: cty.StringVal(readerID), "project": cty.StringVal(project)}),
		"data": nested(cty.StringVal(la.partition), "aws_partition", "current", "partition"),
	})
	if err != nil {
		return nil, nil, err
	}

	if arn.Type() != cty.String {
		return nil, nil, xerrors.Wrap(errDeclShape, localsSubject+auditReaderRoleLocal+" が文字列ではありません")
	}

	if bucket, err = d.bucketStatements(arn, bucketARN); err != nil {
		return nil, nil, err
	}

	if key, err = d.keyStatements(arn, region, bucketARN); err != nil {
		return nil, nil, err
	}

	for _, st := range slices.Concat(bucket, key) {
		if !slices.Equal(outsidePrincipals(st), []string{arn.AsString()}) {
			return nil, nil, xerrors.Wrap(errDeclShape, "宣言の読み手の文 "+policySid(st)+" が、調査用の role ちょうど1つを名指していません")
		}
	}

	return bucket, key, nil
}

func (d auditReaderDecl) bucketStatements(arn cty.Value, bucketARN string) (policyDoc, error) {
	attr, err := singleLocal(d.bucket, "reader_statements")
	if err != nil {
		return nil, err
	}

	v, err := evalDecl(attr.Expr, "reader_statements", map[string]cty.Value{
		"var":   nested(arn, "reader_role_arn"),
		"local": nested(cty.StringVal(bucketARN), "bucket_arn"),
	})
	if err != nil {
		return nil, err
	}

	return declaredStatements(v, "reader_statements")
}

// keyStatements は、audit-evidence が鍵の module へ渡す読み手を、鍵の module の local と文の式へ順に通す。
func (d auditReaderDecl) keyStatements(arn cty.Value, region, bucketARN string) (policyDoc, error) {
	module, err := singleModule(d.main, auditKeyModule)
	if err != nil {
		return nil, err
	}

	given, err := usersItem(module.Body.Attributes["users"])
	if err != nil {
		return nil, err
	}

	readers, err := evalDecl(given, "users."+auditKeyReaders, map[string]cty.Value{
		"local":  nested(arn, auditReaderRoleLocal),
		"module": nested(cty.StringVal(bucketARN), "archive", "bucket_arn"),
	})
	if err != nil {
		return nil, err
	}

	local, err := singleLocal(d.key, auditKeyReaders)
	if err != nil {
		return nil, err
	}

	material, err := evalDecl(local.Expr, auditKeyReaders, map[string]cty.Value{"var": nested(readers, "users", auditKeyReaders)})
	if err != nil {
		return nil, err
	}

	loop, err := readerLoop(d.key)
	if err != nil {
		return nil, err
	}

	v, err := evalDecl(loop, "Key Policy の "+auditKeyReaders+" の文", map[string]cty.Value{
		"local": cty.ObjectVal(map[string]cty.Value{auditKeyReaders: material, "region": cty.StringVal(region)}),
	})
	if err != nil {
		return nil, err
	}

	return declaredStatements(v, "Key Policy の "+auditKeyReaders+" の文")
}

// usersItem は、鍵の module の users（object の式）の、読み手の項目の式。ちょうど1つでなければ errDeclShape。
func usersItem(attr *hclsyntax.Attribute) (hclsyntax.Expression, error) {
	var found []hclsyntax.Expression

	if attr != nil {
		if obj, ok := attr.Expr.(*hclsyntax.ObjectConsExpr); ok {
			for _, item := range obj.Items {
				if objectKey(item.KeyExpr) == auditKeyReaders {
					found = append(found, item.ValueExpr)
				}
			}
		}
	}

	if len(found) != 1 {
		return nil, xerrors.Wrapf(errDeclShape, "%s%s の users の %s が %d 件", moduleSubject, auditKeyModule, auditKeyReaders, len(found))
	}

	return found[0], nil
}

// readerLoop は、鍵の module の、local.cross_account_s3_readers を回して文を組む for 式。ちょうど1つでなければ errDeclShape。
func readerLoop(body *hclsyntax.Body) (hclsyntax.Expression, error) {
	var found []hclsyntax.Expression

	_ = hclsyntax.VisitAll(body, func(node hclsyntax.Node) hcl.Diagnostics {
		loop, ok := node.(*hclsyntax.ForExpr)
		if !ok {
			return nil
		}

		t, diags := hcl.AbsTraversalForExpr(loop.CollExpr)
		if diags.HasErrors() || len(t) != 2 || t.RootName() != "local" {
			return nil
		}

		if a, ok := t[1].(hcl.TraverseAttr); ok && a.Name == auditKeyReaders {
			found = append(found, loop)
		}

		return nil
	})

	if len(found) != 1 {
		return nil, xerrors.Wrapf(errDeclShape, "Key Policy の local.%s を回す for 式が %d 件", auditKeyReaders, len(found))
	}

	return found[0], nil
}

// nested は、v を names の順に入れ子にした object。
func nested(v cty.Value, names ...string) cty.Value {
	for _, name := range slices.Backward(names) {
		v = cty.ObjectVal(map[string]cty.Value{name: v})
	}

	return v
}

// oneFunc は、Terraform の one のうち、要素がちょうど1つの場合だけを持つ。
var oneFunc = function.New(&function.Spec{
	Params: []function.Parameter{{Name: "list", Type: cty.DynamicPseudoType}},
	Type: func(args []cty.Value) (cty.Type, error) {
		v, err := onlyElement(args[0])
		if err != nil {
			return cty.NilType, err
		}

		return v.Type(), nil
	},
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) { return onlyElement(args[0]) },
})

func onlyElement(v cty.Value) (cty.Value, error) {
	if !v.CanIterateElements() || v.LengthInt() != 1 {
		return cty.NilVal, xerrors.Wrap(errDeclShape, "one の要素がちょうど1つではありません")
	}

	return v.AsValueSlice()[0], nil
}

// evalDecl は、expr を vars だけで評価した値。評価できないか、null か、決まらない値を含めば errDeclShape。
func evalDecl(expr hclsyntax.Expression, what string, vars map[string]cty.Value) (cty.Value, error) {
	v, diags := expr.Value(&hcl.EvalContext{
		Variables: vars,
		Functions: map[string]function.Function{"sort": stdlib.SortFunc, "one": oneFunc},
	})
	if diags.HasErrors() || !v.IsWhollyKnown() || v.IsNull() {
		return cty.NilVal, xerrors.Wrap(errDeclShape, what+" を、読み手と保管庫の値だけから評価できません")
	}

	return v, nil
}

// declaredStatements は、評価した文の並び v を揃えたもの。文が無ければ errDeclShape。
func declaredStatements(v cty.Value, what string) (policyDoc, error) {
	raw, err := ctyjson.Marshal(v, v.Type())
	if err != nil {
		return nil, xerrors.Wrap(errDeclShape, what+" を JSON にできません")
	}

	doc, ok := normalizeStatements(raw)
	if !ok {
		return nil, xerrors.Wrap(errDeclShape, what+" が、1件以上の文の並びではありません")
	}

	return doc, nil
}

// normalizeStatements は、文の配列 raw を揃える。1件以上の object の配列でなければ偽。
func normalizeStatements(raw []byte) (policyDoc, bool) {
	var list []map[string]any
	if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return nil, false
	}

	out := make(policyDoc, 0, len(list))

	for _, st := range list {
		m, ok := normalizePolicy(st).(map[string]any)
		if !ok || len(m) == 0 {
			return nil, false
		}

		out = append(out, m)
	}

	return out, true
}

// normalizePolicy は、IAM policy の同じ意味の書き方を揃える。1つの値と要素が1つの配列を同じに扱い、配列の順を問わない。
func normalizePolicy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = normalizePolicy(item)
		}

		return out
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			out = append(out, fmt.Sprint(item))
		}

		slices.Sort(out)

		return out
	default:
		return []string{fmt.Sprint(x)}
	}
}

func policyValues(v any) []string {
	s, _ := v.([]string)

	return s
}

func policySid(st map[string]any) string {
	return auditPublicSid(strings.Join(policyValues(st["Sid"]), ","))
}

// outsidePrincipals は、文が名指す主体のうち、AWS のサービスのほかのもの。NotPrincipal の文は、名指しの外の主体に及ぶので
// policyNotPrincipal を含める。
func outsidePrincipals(st map[string]any) []string {
	var out []string

	if _, ok := st[policyNotPrincipal]; ok {
		out = append(out, policyNotPrincipal)
	}

	kinds, ok := st["Principal"].(map[string]any)
	if !ok {
		return append(out, policyValues(st["Principal"])...)
	}

	for kind, v := range kinds {
		if kind != "Service" {
			out = append(out, policyValues(v)...)
		}
	}

	slices.Sort(out)

	return out
}

// bucketReaders は、Bucket Policy の、サービスのほかの主体を許す文。保管庫の宣言では、調査用の role の文だけがこれに当たる。
func (p policyDoc) bucketReaders() policyDoc {
	return p.allowing(func(st map[string]any) bool { return len(outsidePrincipals(st)) > 0 })
}

// keyReaders は、Key Policy の、鍵のアカウント la の外の主体を許す文のうち、DescribeKey だけを許すのでないもの。消えた role の
// 主体は、AWS が固有の ID に置き換えるので、外の主体に数える。
func (p policyDoc) keyReaders(la auditCaller) policyDoc {
	return p.allowing(func(st map[string]any) bool {
		if slices.Equal(policyValues(st["Action"]), []string{"kms:DescribeKey"}) {
			return false
		}

		return slices.ContainsFunc(outsidePrincipals(st), func(name string) bool {
			return name != la.account && !strings.HasPrefix(name, "arn:"+la.partition+iamARNInfix+la.account+":")
		})
	})
}

// denies は、Deny の文の Sid。
func (p policyDoc) denies() []string {
	var out []string

	for _, st := range p {
		if slices.Contains(policyValues(st["Effect"]), "Deny") {
			out = append(out, policySid(st))
		}
	}

	return out
}

func (p policyDoc) allowing(keep func(map[string]any) bool) policyDoc {
	var out policyDoc

	for _, st := range p {
		if slices.Equal(policyValues(st["Effect"]), []string{"Allow"}) && keep(st) {
			out = append(out, st)
		}
	}

	return out
}

// lacks は、p の文のうち、other に同じ文が無いものの Sid。
func (p policyDoc) lacks(other policyDoc) []string {
	var out []string

	for _, st := range p {
		if !slices.ContainsFunc(other, func(x map[string]any) bool { return reflect.DeepEqual(st, x) }) {
			out = append(out, policySid(st))
		}
	}

	slices.Sort(out)

	return out
}

func checkReaderStatements(r *report, label string, want, got policyDoc) {
	missing, extra := want.lacks(got), got.lacks(want)
	line := fmt.Sprintf("%sが、宣言の調査用の role の文とちょうど一致する（%d 件、宣言 %d）", label, len(got), len(want))

	if len(missing) > 0 {
		line += "。宣言どおりの文が無い" + listed(missing)
	}

	if len(extra) > 0 {
		line += "。宣言と違う文が在る" + listed(extra)
	}

	r.check(len(missing) == 0 && len(extra) == 0 && len(got) == len(want), line)
}

// readPolicy は、応答の Policy の文を揃えて返す。読めなければ errAWSResponse。
func readPolicy(c *client, what string, args ...string) (policyDoc, error) {
	var resp struct {
		Policy string `json:"Policy"`
	}

	if err := c.read(&resp, args...); err != nil {
		return nil, quietAWS(what, err)
	}

	var doc struct {
		Statement json.RawMessage `json:"Statement"`
	}

	if err := json.Unmarshal([]byte(resp.Policy), &doc); err != nil {
		return nil, xerrors.Wrap(errAWSResponse, what+": Policy を読めません")
	}

	out, ok := normalizeStatements(doc.Statement)
	if !ok {
		return nil, xerrors.Wrap(errAWSResponse, what+": Statement の配列を読めません")
	}

	return out, nil
}

// checkAuditReader は、log-archive のアカウントの資格情報で、保管庫の Bucket Policy と証跡の鍵の Key Policy の両方が、宣言の
// 調査用の role ちょうど1つに、宣言の範囲の読み取りを許していることを確かめる。別のアカウントの role の読み取りには両方の許可が
// 要るので、片方だけでは NG にする。role の側の IAM policy と、読めることそのものは見ない。Bucket Policy の Deny は、
// audit-vault-check が文の Sid と Effect の全体で見る。
func checkAuditReader(o options, c *client, w io.Writer) error {
	d, err := readAuditReaderDecl(o)
	if err != nil {
		return err
	}

	la, err := readCaller(c)
	if err != nil {
		return quietAWS("sts get-caller-identity", err)
	}

	org, err := readOrgIdentity(c)
	if err != nil {
		return err
	}

	ids, err := auditSharedIDs(c, la, o.project, org)
	if err != nil {
		return err
	}

	if ids[d.env] == "" {
		return xerrors.Wrap(errPrecondition, "読み手の env "+d.env+" が、アカウントの ID の対応表にありません")
	}

	v := auditNames(o.project, o.region, la)

	wantBucket, wantKey, err := d.statements(o.project, o.region, ids[d.env], v.bucketARN, la)
	if err != nil {
		return err
	}

	r := newReport(w, "log-archive の証跡の読み手（"+d.env+" の調査用の role）")

	bucket, err := readPolicy(c, "s3api get-bucket-policy", "s3api", "get-bucket-policy", flagBucket, v.bucket)
	if err != nil {
		return err
	}

	checkReaderStatements(r, "保管庫の Bucket Policy の、サービスのほかの主体を許す文", wantBucket, bucket.bucketReaders())

	if err := checkReaderKey(c, r, v, la, wantKey); err != nil {
		return err
	}

	return r.result()
}

// defaultBucketKey は、Bucket の既定の暗号化が SSE-KMS で使う鍵の値。SSE-KMS でなければ空。規則がちょうど1つでなければ
// errAWSResponse。
func defaultBucketKey(c *client, bucket string) (string, error) {
	const what = "s3api get-bucket-encryption"

	var resp struct {
		Config struct {
			Rules []struct {
				Default struct {
					Algorithm string `json:"SSEAlgorithm"`
					KeyID     string `json:"KMSMasterKeyID"`
				} `json:"ApplyServerSideEncryptionByDefault"`
			} `json:"Rules"`
		} `json:"ServerSideEncryptionConfiguration"`
	}

	if err := c.read(&resp, "s3api", "get-bucket-encryption", flagBucket, bucket); err != nil {
		return "", quietAWS(what, err)
	}

	if len(resp.Config.Rules) != 1 {
		return "", xerrors.Wrap(errAWSResponse, what+": 既定の暗号化の規則がちょうど1つではありません")
	}

	if d := resp.Config.Rules[0].Default; d.Algorithm == "aws:kms" {
		return d.KeyID, nil
	}

	return "", nil
}

func checkReaderKey(c *client, r *report, v auditVault, la auditCaller, want policyDoc) error {
	var resp struct {
		Key *struct {
			Arn   string `json:"Arn"`
			State string `json:"KeyState"`
		} `json:"KeyMetadata"`
	}

	found, err := c.readOptional(kmsNotFoundCode, &resp, "kms", "describe-key", flagKeyID, v.aliasARN)
	if err != nil {
		return quietAWS("kms describe-key", err)
	}

	bucketKey, err := defaultBucketKey(c, v.bucket)
	if err != nil {
		return err
	}

	const label = "証跡の鍵の Key Policy の、ほかのアカウントの主体に DescribeKey のほかを許す文"

	keyOK := found && resp.Key != nil && strings.HasPrefix(resp.Key.Arn, v.keyARNPrefix) && len(resp.Key.Arn) > len(v.keyARNPrefix)
	r.check(keyOK && resp.Key.State == "Enabled", "証跡の鍵の alias が、このアカウントの Enabled の鍵を指す")
	r.check(keyOK && bucketKey == resp.Key.Arn, "保管庫の既定の暗号化が、その鍵を ARN で指す")

	if !keyOK {
		r.ng(label + "（鍵を引けないので確かめていません）")

		return nil
	}

	key, err := readPolicy(c, "kms get-key-policy", "kms", "get-key-policy", flagKeyID, resp.Key.Arn, "--policy-name", "default")
	if err != nil {
		return err
	}

	checkReaderStatements(r, label, want, key.keyReaders(la))

	denies := key.denies()
	r.check(len(denies) == 0, "証跡の鍵の Key Policy に Deny の文が無い"+listed(denies))

	return nil
}
