package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"
)

const (
	arSecurity = "333333333333"
	arOther    = "444444444444"
	arRole     = "arn:aws:iam::" + arSecurity + ":role/tabp-security-sec-audit-reader"
	arBucket   = "arn:aws:s3:::" + auditBucket
	// arUsecase は、実物の usecases/ と modules/ へ相対で届く workload root の場所。root の main.tf だけを合成で渡す。
	arUsecase    = "../../../env/log-archive"
	arKeyPolicy  = "kms get-key-policy --key-id " + auditKeyARN + " --policy-name default"
	arEncryption = "s3api get-bucket-encryption --bucket " + auditBucket
	arRootTF     = `module "audit_evidence" {
	source                  = "../../usecases/audit-evidence"
	project                 = "tabp"
	audit_reader_account_id = local.account_ids["security"]
}
`
)

// arOptions は、root を合成し、audit-evidence と modules/kms は実物を読む options。
func arOptions(root string) options {
	o := testOptions()
	o.usecase = arUsecase
	o.readFile = arReadFile(root)

	return o
}

func arReadFile(root string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		if name == path.Join(arUsecase, auditRootFile) {
			return []byte(root), nil
		}

		return os.ReadFile(name)
	}
}

// arRunFiles は、入口の表の起動に渡す宣言。root を合成し、audit-evidence と modules/kms は実物の中身を testUsecase から届く場所に置く。
func arRunFiles(t *testing.T) map[string]string {
	t.Helper()

	files := map[string]string{path.Join(testUsecase, auditRootFile): arRootTF}

	for _, name := range []string{
		"../../usecases/audit-evidence/" + auditRootFile,
		"../../usecases/audit-evidence/" + auditPolicyFile,
		"../../modules/kms/" + kmsPolicyFile,
	} {
		b, err := os.ReadFile(path.Join(arUsecase, name))
		require.NoError(t, err)

		files[path.Join(testUsecase, name)] = string(b)
	}

	return files
}

// arBucketReaders と arKeyReader は、宣言から組まれるはずの文。実物の宣言と別に書き、宣言だけが変わればこのテストが落ちる。
func arBucketReaders() []map[string]any {
	return []map[string]any{
		{"Sid": "AuditReaderListBucket", "Effect": "Allow", "Principal": map[string]any{"AWS": arRole}, "Action": []string{"s3:ListBucketVersions", "s3:ListBucket"}, "Resource": arBucket},
		{"Sid": "AuditReaderGetObjects", "Effect": "Allow", "Principal": map[string]any{"AWS": arRole}, "Action": []string{"s3:GetObject", "s3:GetObjectVersion"}, "Resource": arBucket + "/AWSLogs/*"},
	}
}

func arKeyReader() map[string]any {
	return map[string]any{
		"Sid": "CrossAccountRolesViaS3Read0", "Effect": "Allow", "Principal": map[string]any{"AWS": arRole}, "Action": "kms:Decrypt", "Resource": "*",
		"Condition": map[string]any{
			"StringEquals": map[string]any{"kms:ViaService": "s3." + testRegion + ".amazonaws.com"},
			"StringLike":   map[string]any{"kms:EncryptionContext:aws:s3:arn": arBucket + "/AWSLogs/*"},
		},
	}
}

func arBucketRest() []map[string]any {
	return []map[string]any{
		{"Sid": "DenyPlain", "Effect": "Deny", "Principal": "*", "Action": "s3:*", "Resource": "*"},
		{"Sid": "TrailWrite", "Effect": "Allow", "Principal": map[string]any{"Service": "cloudtrail.amazonaws.com"}, "Action": "s3:PutObject", "Resource": "*"},
	}
}

func arKeyRest() []map[string]any {
	return []map[string]any{
		{"Sid": "Administration", "Effect": "Allow", "Principal": map[string]any{"AWS": "arn:aws:iam::" + auditLA + ":root"}, "Action": "kms:Put*", "Resource": "*"},
		{"Sid": "Replication", "Effect": "Allow", "Principal": map[string]any{"AWS": "arn:aws:iam::" + auditLA + ":role/r"}, "Action": "kms:Decrypt", "Resource": "*"},
		{"Sid": "CrossAccountDescribeKey", "Effect": "Allow", "Principal": map[string]any{"AWS": []string{"arn:aws:iam::" + arOther + ":root"}}, "Action": "kms:DescribeKey", "Resource": "*"},
	}
}

// arEncrypted は、既定の暗号化が鍵 key の SSE-KMS の応答。
func arEncrypted(key string) awsResult {
	return ok(`{"ServerSideEncryptionConfiguration":{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"aws:kms","KMSMasterKeyID":"` + key + `"}}]}}`)
}

func arPolicy(t *testing.T, statements ...map[string]any) awsResult {
	t.Helper()

	return policyOf(t, auditJSON(t, map[string]any{"Version": "2012-10-17", "Statement": statements}))
}

func arResponses(t *testing.T) map[string]awsResult {
	t.Helper()

	return map[string]awsResult{
		callerIdentity: callerOf(auditLA),
		describeOrg:    ok(`{"Organization":{"Id":"` + auditOrgID + `","MasterAccountId":"` + auditAdmin + `"}}`),
		gdAccountIDs:   gdIDs(`{"security":"` + arSecurity + `","log-archive":"` + auditLA + `","dev":"` + arOther + `"}`),
		getPolicy:      arPolicy(t, append(arBucketRest(), arBucketReaders()...)...),
		describeAlias:  ok(`{"KeyMetadata":{"Arn":"` + auditKeyARN + `","KeyState":"Enabled"}}`),
		arKeyPolicy:    arPolicy(t, append(arKeyRest(), arKeyReader())...),
		arEncryption:   arEncrypted(auditKeyARN),
	}
}

func arRun(t *testing.T, responses map[string]awsResult) (string, error) {
	t.Helper()

	var out bytes.Buffer

	err := checkAuditReader(arOptions(arRootTF), testClient(newFakeAWS(t, responses)), &out)

	return out.String(), err
}

func arDoc(t *testing.T, statements ...map[string]any) policyDoc {
	t.Helper()

	doc, ok := normalizeStatements([]byte(auditJSON(t, statements)))
	require.True(t, ok)

	return doc
}

// arWith は、st の写しの key を v に置き換えたもの。
func arWith(st map[string]any, key string, v any) map[string]any {
	out := maps.Clone(st)
	out[key] = v

	return out
}

func arCaller() auditCaller { return auditCaller{account: auditLA, partition: "aws"} }

func arDecl(t *testing.T) auditReaderDecl {
	t.Helper()

	d, err := readAuditReaderDecl(arOptions(arRootTF))
	require.NoError(t, err)

	return d
}

func Test_readAuditReaderDecl(t *testing.T) {
	t.Parallel()

	t.Run("読み手の env と、実物の宣言の3つのファイルを読む", func(t *testing.T) {
		t.Parallel()

		d := arDecl(t)
		assert.Equal(t, "security", d.env)
		assert.NotNil(t, d.main)
		assert.NotNil(t, d.bucket)
		assert.NotNil(t, d.key)
	})

	line := "\taudit_reader_account_id = local.account_ids[\"security\"]\n"

	for name, c := range map[string]struct {
		root string
		want error
	}{
		"読み手を渡していない":     {strings.Replace(arRootTF, line, "", 1), errPrecondition},
		"読み手が null":      {strings.Replace(arRootTF, line, "\taudit_reader_account_id = null\n", 1), errPrecondition},
		"読み手が ID のリテラル":  {strings.Replace(arRootTF, line, "\taudit_reader_account_id = \""+arSecurity+"\"\n", 1), errDeclShape},
		"読み手が条件式":        {strings.Replace(arRootTF, line, "\taudit_reader_account_id = true ? null : null\n", 1), errDeclShape},
		"project が違う":    {strings.Replace(arRootTF, `"tabp"`, `"other"`, 1), errDeclShape},
		"module が無い":     {"locals {}\n", errDeclShape},
		"source の先が読めない": {strings.Replace(arRootTF, "usecases/audit-evidence", "usecases/none", 1), errHCL},
	} {
		t.Run(name+"なら止まる", func(t *testing.T) {
			t.Parallel()

			_, err := readAuditReaderDecl(arOptions(c.root))
			require.ErrorIs(t, err, c.want)
		})
	}

	for _, name := range []string{"env/log-archive/" + auditRootFile, auditPolicyFile, "modules/kms/" + kmsPolicyFile} {
		t.Run(name+"が読めなければ errHCL", func(t *testing.T) {
			t.Parallel()

			o := arOptions(arRootTF)
			read := o.readFile
			o.readFile = func(file string) ([]byte, error) {
				if strings.HasSuffix(file, name) {
					return nil, os.ErrNotExist
				}

				return read(file)
			}

			_, err := readAuditReaderDecl(o)
			require.ErrorIs(t, err, errHCL)
		})
	}

	t.Run("鍵の module の宣言に Deny の文が在れば errDeclShape", func(t *testing.T) {
		t.Parallel()

		o := arOptions(arRootTF)
		read := o.readFile
		o.readFile = func(file string) ([]byte, error) {
			b, err := read(file)
			if strings.HasSuffix(file, "modules/kms/"+kmsPolicyFile) {
				b = append(b, "\nlocals {\nx = { Effect = \"Deny\" }\n}\n"...)
			}

			return b, err
		}

		_, err := readAuditReaderDecl(o)
		require.ErrorIs(t, err, errDeclShape)
	})
}

func Test_auditReaderDecl_statements(t *testing.T) {
	t.Parallel()

	t.Run("実物の宣言から、調査用の role の文を両方の policy の分だけ組む", func(t *testing.T) {
		t.Parallel()

		bucket, key, err := arDecl(t).statements(testProject, testRegion, arSecurity, arBucket, arCaller())
		require.NoError(t, err)
		assert.Equal(t, arDoc(t, arBucketReaders()...), bucket)
		assert.Equal(t, arDoc(t, arKeyReader()), key)
	})

	t.Run("宣言の文が調査用の role のほかも名指せば errDeclShape", func(t *testing.T) {
		t.Parallel()

		d := arDecl(t)
		d.bucket = parseHCL(t, `locals {
	reader_statements = [{ Sid = "R", Effect = "Allow", Principal = { AWS = [var.reader_role_arn, "*"] } }]
}
`)

		_, _, err := d.statements(testProject, testRegion, arSecurity, arBucket, arCaller())
		require.ErrorIs(t, err, errDeclShape)
		assert.Contains(t, err.Error(), "R が、調査用の role ちょうど1つ")
	})

	t.Run("role の ARN を渡した値だけから組めなければ errDeclShape", func(t *testing.T) {
		t.Parallel()

		d := arDecl(t)
		d.main = parseHCL(t, "locals {\naudit_reader_role_arn = var.unknown\n}\n")

		_, _, err := d.statements(testProject, testRegion, arSecurity, arBucket, arCaller())
		require.ErrorIs(t, err, errDeclShape)
	})

	t.Run("role の ARN が文字列でなければ errDeclShape", func(t *testing.T) {
		t.Parallel()

		d := arDecl(t)
		d.main = parseHCL(t, "locals {\naudit_reader_role_arn = 1\n}\n")

		_, _, err := d.statements(testProject, testRegion, arSecurity, arBucket, arCaller())
		require.ErrorIs(t, err, errDeclShape)
	})
}

func Test_auditReaderDecl_bucketStatements(t *testing.T) {
	t.Parallel()

	t.Run("role と保管庫の ARN を入れた文を返す", func(t *testing.T) {
		t.Parallel()

		got, err := arDecl(t).bucketStatements(cty.StringVal(arRole), arBucket)
		require.NoError(t, err)
		assert.Equal(t, arDoc(t, arBucketReaders()...), got)
	})

	t.Run("宣言に読み手の文の local が無ければ errDeclShape", func(t *testing.T) {
		t.Parallel()

		_, err := auditReaderDecl{bucket: parseHCL(t, "locals {}\n")}.bucketStatements(cty.StringVal(arRole), arBucket)
		require.ErrorIs(t, err, errDeclShape)
	})
}

func Test_auditReaderDecl_keyStatements(t *testing.T) {
	t.Parallel()

	t.Run("鍵の module へ渡す読み手を、鍵の module の式で文にする", func(t *testing.T) {
		t.Parallel()

		got, err := arDecl(t).keyStatements(cty.StringVal(arRole), testRegion, arBucket)
		require.NoError(t, err)
		assert.Equal(t, arDoc(t, arKeyReader()), got)
	})

	t.Run("鍵の module に読み手の local が無ければ errDeclShape", func(t *testing.T) {
		t.Parallel()

		d := arDecl(t)
		d.key = parseHCL(t, "locals {}\n")

		_, err := d.keyStatements(cty.StringVal(arRole), testRegion, arBucket)
		require.ErrorIs(t, err, errDeclShape)
	})
}

func Test_usersItem(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want bool
	}{
		"読み手の項目がちょうど1つ": {`users = { roles = [], cross_account_s3_readers = [] }`, true},
		"読み手の項目が無い":     {`users = { roles = [] }`, false},
		"読み手の項目が2つ":     {`users = { cross_account_s3_readers = [], "cross_account_s3_readers" = [] }`, false},
		"object の式でない":  {`users = local.users`, false},
		"users が無い":     {``, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := usersItem(parseHCL(t, c.src+"\n").Attributes["users"])
			if c.want {
				require.NoError(t, err)
				assert.NotNil(t, got)

				return
			}

			require.ErrorIs(t, err, errDeclShape)
		})
	}
}

func Test_readerLoop(t *testing.T) {
	t.Parallel()

	const loop = "[for i, r in local.cross_account_s3_readers : { Sid = i }]"

	for name, c := range map[string]struct {
		src  string
		want bool
	}{
		"読み手を回す for 式がちょうど1つ": {"concat(" + loop + ", [for r in local.cross_account_s3_writers : r])", true},
		"for 式が無い": {"[]", false},
		"for 式が2つ": {"concat(" + loop + ", " + loop + ")", false},
		"var を回す":  {"[for r in var.cross_account_s3_readers : r]", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := readerLoop(parseHCL(t, "locals {\nx = "+c.src+"\n}\n"))
			if c.want {
				require.NoError(t, err)
				assert.IsType(t, &hclsyntax.ForExpr{}, got)

				return
			}

			require.ErrorIs(t, err, errDeclShape)
		})
	}
}

func Test_nested(t *testing.T) {
	t.Parallel()

	t.Run("名前の順に外から入れ子にする", func(t *testing.T) {
		t.Parallel()

		got := nested(cty.StringVal("v"), "a", "b")
		assert.Equal(t, "v", got.GetAttr("a").GetAttr("b").AsString())
	})
}

func Test_onlyElement(t *testing.T) {
	t.Parallel()

	t.Run("要素が1つならその要素", func(t *testing.T) {
		t.Parallel()

		got, err := onlyElement(cty.TupleVal([]cty.Value{cty.StringVal("a")}))
		require.NoError(t, err)
		assert.Equal(t, "a", got.AsString())
	})

	for name, v := range map[string]cty.Value{
		"空":     cty.EmptyTupleVal,
		"2つ":    cty.TupleVal([]cty.Value{cty.StringVal("a"), cty.StringVal("b")}),
		"並びでない": cty.StringVal("a"),
	} {
		t.Run(name+"なら誤り", func(t *testing.T) {
			t.Parallel()

			_, err := onlyElement(v)
			require.Error(t, err)
		})
	}
}

func Test_evalDecl(t *testing.T) {
	t.Parallel()

	expr := func(t *testing.T, src string) hclsyntax.Expression {
		t.Helper()

		return parseHCL(t, "x = "+src+"\n").Attributes["x"].Expr
	}

	t.Run("渡した値と sort・one だけで評価する", func(t *testing.T) {
		t.Parallel()

		got, err := evalDecl(expr(t, `sort([one([local.b]), "a"])`), "x", map[string]cty.Value{"local": nested(cty.StringVal("b"), "b")})
		require.NoError(t, err)
		assert.Equal(t, []cty.Value{cty.StringVal("a"), cty.StringVal("b")}, got.AsValueSlice())
	})

	for name, src := range map[string]string{"渡していない値": "var.x", "持たない関数": `upper("a")`, "null": "null", "one の要素が2つ": "one([1, 2])"} {
		t.Run(name+"は errDeclShape", func(t *testing.T) {
			t.Parallel()

			_, err := evalDecl(expr(t, src), "x", nil)
			require.ErrorIs(t, err, errDeclShape)
		})
	}
}

func Test_declaredStatements(t *testing.T) {
	t.Parallel()

	t.Run("評価した文を揃える", func(t *testing.T) {
		t.Parallel()

		got, err := declaredStatements(cty.TupleVal([]cty.Value{nested(cty.StringVal("S"), "Sid")}), "x")
		require.NoError(t, err)
		assert.Equal(t, policyDoc{{"Sid": []string{"S"}}}, got)
	})

	for name, v := range map[string]cty.Value{"文が無い": cty.EmptyTupleVal, "文の並びでない": cty.StringVal("a")} {
		t.Run(name+"なら errDeclShape", func(t *testing.T) {
			t.Parallel()

			_, err := declaredStatements(v, "x")
			require.ErrorIs(t, err, errDeclShape)
		})
	}
}

func Test_normalizeStatements(t *testing.T) {
	t.Parallel()

	t.Run("文の配列を揃える", func(t *testing.T) {
		t.Parallel()

		got, ok := normalizeStatements([]byte(`[{"Action":["b","a"]}]`))
		assert.True(t, ok)
		assert.Equal(t, policyDoc{{"Action": []string{"a", "b"}}}, got)
	})

	for name, src := range map[string]string{"空の配列": `[]`, "配列でない": `{"Sid":"a"}`, "空の文": `[{}]`, "null の文": `[null]`, "無い": ``} {
		t.Run(name+"は読まない", func(t *testing.T) {
			t.Parallel()

			_, ok := normalizeStatements([]byte(src))
			assert.False(t, ok)
		})
	}
}

func Test_normalizePolicy(t *testing.T) {
	t.Parallel()

	parse := func(t *testing.T, src string) any {
		t.Helper()

		var v any
		require.NoError(t, json.Unmarshal([]byte(src), &v))

		return normalizePolicy(v)
	}

	t.Run("1つの値と要素が1つの配列、配列の順の違いを同じにする", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, parse(t, `{"P":{"AWS":"x"},"A":["b","a"]}`), parse(t, `{"P":{"AWS":["x"]},"A":["a","b"]}`))
	})

	t.Run("要素の多い配列は同じにしない", func(t *testing.T) {
		t.Parallel()
		assert.NotEqual(t, parse(t, `{"A":"a"}`), parse(t, `{"A":["a","b"]}`))
	})
}

func Test_policyValues(t *testing.T) {
	t.Parallel()

	t.Run("揃えた値の並びを返し、object と無い値は空", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a"}, policyValues([]string{"a"}))
		assert.Empty(t, policyValues(map[string]any{}))
		assert.Empty(t, policyValues(nil))
	})
}

func Test_policySid(t *testing.T) {
	t.Parallel()

	t.Run("Sid を返し、形の違う Sid は伏せる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "Read0", policySid(map[string]any{"Sid": []string{"Read0"}}))
		assert.Equal(t, "<形の違う Sid>", policySid(map[string]any{"Sid": []string{"a b"}}))
	})
}

func Test_outsidePrincipals(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		st   map[string]any
		want []string
	}{
		"サービスだけなら空":             {map[string]any{"Principal": map[string]any{"Service": "s"}}, nil},
		"AWS の主体":               {map[string]any{"Principal": map[string]any{"AWS": []string{"b", "a"}, "Service": "s"}}, []string{"a", "b"}},
		"Federated の主体":         {map[string]any{"Principal": map[string]any{"Federated": "f"}}, []string{"f"}},
		"すべての主体":                {map[string]any{"Principal": "*"}, []string{"*"}},
		"NotPrincipal":          {map[string]any{policyNotPrincipal: map[string]any{"AWS": "a"}}, []string{policyNotPrincipal}},
		"Principal が無ければ空（文の外）": {map[string]any{"Sid": "S"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, outsidePrincipals(arDoc(t, c.st)[0]))
		})
	}
}

func Test_policyDoc_bucketReaders(t *testing.T) {
	t.Parallel()

	t.Run("サービスだけの文と Deny を除く", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, arDoc(t, arBucketReaders()...), arDoc(t, append(arBucketRest(), arBucketReaders()...)...).bucketReaders())
	})
}

func Test_policyDoc_keyReaders(t *testing.T) {
	t.Parallel()

	t.Run("鍵のアカウントの主体と DescribeKey だけの文を除く", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, arDoc(t, arKeyReader()), arDoc(t, append(arKeyRest(), arKeyReader())...).keyReaders(arCaller()))
	})

	for name, st := range map[string]map[string]any{
		"すべての主体":               arWith(arKeyReader(), "Principal", "*"),
		"消えた role の固有の ID":     arWith(arKeyReader(), "Principal", map[string]any{"AWS": "AROAEXAMPLE"}),
		"別のアカウントの ID だけの主体":    arWith(arKeyReader(), "Principal", map[string]any{"AWS": arOther}),
		"DescribeKey と復号を併せた文": arWith(arKeyReader(), "Action", []string{"kms:DescribeKey", "kms:Decrypt"}),
	} {
		t.Run(name+"は数える", func(t *testing.T) {
			t.Parallel()
			assert.Len(t, arDoc(t, st).keyReaders(arCaller()), 1)
		})
	}

	t.Run("鍵のアカウントの ID だけの主体は数えない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, arDoc(t, arWith(arKeyReader(), "Principal", map[string]any{"AWS": auditLA})).keyReaders(arCaller()))
	})
}

func Test_policyDoc_denies(t *testing.T) {
	t.Parallel()

	t.Run("Deny の文の Sid だけを返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"B"}, arDoc(t, map[string]any{"Sid": "A", "Effect": "Allow"}, map[string]any{"Sid": "B", "Effect": "Deny"}).denies())
	})
}

func Test_allowsOnly(t *testing.T) {
	t.Parallel()

	t.Run("どの Effect も字面の Allow なら真、入れ子の式の中の Deny と字面でない Effect は偽", func(t *testing.T) {
		t.Parallel()
		assert.False(t, allowsOnly(parseHCL(t, "locals {\nx = concat([], [for a in var.y : { Sid = a, Effect = \"Deny\" }])\n}\n")))
		assert.False(t, allowsOnly(parseHCL(t, "locals {\nx = [{ Effect = local.effect }]\n}\n")))
		assert.True(t, allowsOnly(parseHCL(t, "locals {\nx = [{ Sid = \"Deny\", Effect = \"Allow\" }]\n}\n")))
	})
}

func Test_defaultBucketKey(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, res awsResult) (string, error) {
		t.Helper()

		return defaultBucketKey(testClient(newFakeAWS(t, map[string]awsResult{arEncryption: res})), auditBucket)
	}

	t.Run("SSE-KMS の鍵を返し、ほかの方式なら空", func(t *testing.T) {
		t.Parallel()

		got, err := read(t, arEncrypted(auditKeyARN))
		require.NoError(t, err)
		assert.Equal(t, auditKeyARN, got)

		got, err = read(t, ok(`{"ServerSideEncryptionConfiguration":{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256","KMSMasterKeyID":"k"}}]}}`))
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("規則がちょうど1つでなければ errAWSResponse", func(t *testing.T) {
		t.Parallel()

		_, err := read(t, ok(`{}`))
		require.ErrorIs(t, err, errAWSResponse)
	})

	t.Run("読めなければ errAWSFailed", func(t *testing.T) {
		t.Parallel()

		_, err := read(t, fail(t, "An error occurred (AccessDenied) when calling the GetBucketEncryption operation: x"))
		require.ErrorIs(t, err, errAWSFailed)
	})
}

func Test_policyDoc_allowing(t *testing.T) {
	t.Parallel()

	t.Run("Allow のうち keep が真の文だけを返す", func(t *testing.T) {
		t.Parallel()

		doc := arDoc(t, map[string]any{"Sid": "A", "Effect": "Allow"}, map[string]any{"Sid": "B", "Effect": "Allow"}, map[string]any{"Sid": "C", "Effect": "Deny"})
		got := doc.allowing(func(st map[string]any) bool { return policySid(st) != "B" })
		assert.Equal(t, doc[:1], got)
	})
}

func Test_policyDoc_lacks(t *testing.T) {
	t.Parallel()

	t.Run("同じ文の無いものの Sid を返す", func(t *testing.T) {
		t.Parallel()

		a, b := map[string]any{"Sid": "A", "Action": "x"}, map[string]any{"Sid": "B"}
		assert.Equal(t, []string{"A"}, arDoc(t, a, b).lacks(arDoc(t, b, arWith(a, "Action", "y"))))
		assert.Empty(t, arDoc(t, a).lacks(arDoc(t, a, b)))
	})
}

func Test_checkReaderStatements(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, got policyDoc) (string, error) {
		t.Helper()

		var out bytes.Buffer

		r := newReport(&out, "t")
		checkReaderStatements(r, "文", arDoc(t, arKeyReader()), got)

		return out.String(), r.result()
	}

	t.Run("同じ文だけなら通る", func(t *testing.T) {
		t.Parallel()

		out, err := run(t, arDoc(t, arKeyReader()))
		require.NoError(t, err)
		assert.Contains(t, out, "✅")
	})

	t.Run("同じ文が2つ在れば errNG", func(t *testing.T) {
		t.Parallel()

		_, err := run(t, arDoc(t, arKeyReader(), arKeyReader()))
		require.ErrorIs(t, err, errNG)
	})

	t.Run("違う文は、無い側と在る側の Sid を出して errNG", func(t *testing.T) {
		t.Parallel()

		out, err := run(t, arDoc(t, arWith(arWith(arKeyReader(), "Sid", "Extra"), "Action", "kms:*")))
		require.ErrorIs(t, err, errNG)
		assert.Contains(t, out, "宣言どおりの文が無い（CrossAccountRolesViaS3Read0）")
		assert.Contains(t, out, "宣言と違う文が在る（Extra）")
	})
}

func Test_readPolicy(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, res awsResult) (policyDoc, error) {
		t.Helper()

		return readPolicy(testClient(newFakeAWS(t, map[string]awsResult{getPolicy: res})), "w", strings.Fields(getPolicy)...)
	}

	t.Run("文を揃えて返す", func(t *testing.T) {
		t.Parallel()

		got, err := read(t, arPolicy(t, map[string]any{"Sid": "S"}))
		require.NoError(t, err)
		assert.Equal(t, policyDoc{{"Sid": []string{"S"}}}, got)
	})

	for name, res := range map[string]func(*testing.T) awsResult{
		"Policy が無い":        func(*testing.T) awsResult { return ok(`{}`) },
		"Policy が JSON でない": func(t *testing.T) awsResult { return policyOf(t, "x") },
		"文が無い":              func(t *testing.T) awsResult { return policyOf(t, `{"Statement":[]}`) },
	} {
		t.Run(name+"なら errAWSResponse", func(t *testing.T) {
			t.Parallel()

			_, err := read(t, res(t))
			require.ErrorIs(t, err, errAWSResponse)
		})
	}

	t.Run("aws の失敗の文に、応答のアカウントの ID を載せない", func(t *testing.T) {
		t.Parallel()

		_, err := read(t, fail(t, "An error occurred (AccessDenied) when calling: "+auditLA))
		require.ErrorIs(t, err, errAWSFailed)
		assert.NotContains(t, err.Error(), auditLA)
	})
}

func Test_checkAuditReader(t *testing.T) {
	t.Parallel()

	t.Run("両方の policy が宣言の文どおりなら通り、アカウントの ID を出さない", func(t *testing.T) {
		t.Parallel()

		out, err := arRun(t, arResponses(t))
		require.NoError(t, err)
		assert.Equal(t, 5, strings.Count(out, "✅"))

		for _, id := range []string{auditAdmin, auditLA, arSecurity, arOther} {
			assert.NotContains(t, out, id)
		}
	})

	readers := arBucketReaders()
	otherService := maps.Clone(arKeyReader()["Condition"].(map[string]any))
	otherService["StringEquals"] = map[string]any{"kms:ViaService": "sqs." + testRegion + ".amazonaws.com"}
	other := map[string]any{"AWS": strings.Replace(arRole, arSecurity, arOther, 1)}

	for name, c := range map[string]struct {
		key        string
		statements []map[string]any
	}{
		"Bucket Policy に読み手が無い":        {getPolicy, arBucketRest()},
		"Bucket Policy の一方の文だけ":        {getPolicy, readers[:1]},
		"Bucket Policy が別のアカウントの role": {getPolicy, []map[string]any{readers[0], arWith(readers[1], "Principal", other)}},
		"Bucket Policy が別の名前の role":    {getPolicy, []map[string]any{readers[0], arWith(readers[1], "Principal", map[string]any{"AWS": arRole + "2"})}},
		"Bucket Policy の範囲が広い":         {getPolicy, []map[string]any{readers[0], arWith(readers[1], "Resource", arBucket+"/*")}},
		"Bucket Policy に別の読み手も在る":      {getPolicy, append(arBucketReaders(), arWith(arWith(readers[1], "Sid", "More"), "Principal", "*"))},
		"Key Policy に読み手が無い":           {arKeyPolicy, arKeyRest()},
		"Key Policy が消えた role の固有の ID": {arKeyPolicy, []map[string]any{arWith(arKeyReader(), "Principal", map[string]any{"AWS": "AROAEXAMPLE"})}},
		"Key Policy が2つの role を名指す":    {arKeyPolicy, []map[string]any{arWith(arKeyReader(), "Principal", map[string]any{"AWS": []string{arRole, arRole + "2"}})}},
		"Key Policy に Condition が無い":   {arKeyPolicy, []map[string]any{arWith(arKeyReader(), "Condition", map[string]any{})}},
		"Key Policy の経由のサービスが違う":       {arKeyPolicy, []map[string]any{arWith(arKeyReader(), "Condition", otherService)}},
		"Key Policy に Deny が在る":        {arKeyPolicy, []map[string]any{arKeyReader(), {"Sid": "Stop", "Effect": "Deny", "Principal": "*", "Action": "kms:Decrypt", "Resource": "*"}}},
		"Key Policy に別の読み手も在る":         {arKeyPolicy, []map[string]any{arKeyReader(), arWith(arWith(arKeyReader(), "Sid", "More"), "Principal", other)}},
	} {
		t.Run(name+"なら、ほかの行が通っても errNG", func(t *testing.T) {
			t.Parallel()

			rs := arResponses(t)
			rs[c.key] = arPolicy(t, c.statements...)

			out, err := arRun(t, rs)
			require.ErrorIs(t, err, errNG)
			assert.Equal(t, 4, strings.Count(out, "✅"))
			assert.Equal(t, 1, strings.Count(out, "❌"))
		})
	}

	t.Run("保管庫が alias の指す鍵と別の鍵を使えば errNG", func(t *testing.T) {
		t.Parallel()

		rs := arResponses(t)
		rs[arEncryption] = arEncrypted(auditKeyARN + "1")
		out, err := arRun(t, rs)
		require.ErrorIs(t, err, errNG)
		assert.Contains(t, out, "❌ 保管庫の既定の暗号化が")
	})

	t.Run("Bucket Policy を読めなければ、鍵へ進まずに止まる", func(t *testing.T) {
		t.Parallel()

		rs := arResponses(t)
		rs[getPolicy] = fail(t, "An error occurred (AccessDenied) when calling the GetBucketPolicy operation: x")
		out, err := arRun(t, rs)
		require.ErrorIs(t, err, errAWSFailed)
		assert.NotContains(t, out, "鍵")
	})

	t.Run("資格情報が対応表の log-archive でなければ errPrecondition", func(t *testing.T) {
		t.Parallel()

		rs := arResponses(t)
		rs[callerIdentity] = callerOf(arOther)
		_, err := arRun(t, rs)
		require.ErrorIs(t, err, errPrecondition)
	})

	t.Run("対応表に読み手の env が無ければ errPrecondition", func(t *testing.T) {
		t.Parallel()

		rs := arResponses(t)
		rs[gdAccountIDs] = gdIDs(`{"log-archive":"` + auditLA + `"}`)
		_, err := arRun(t, rs)
		require.ErrorIs(t, err, errPrecondition)
	})
}

func Test_checkReaderKey(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, alias awsResult, keyPolicy bool) (string, error) {
		t.Helper()

		rs := map[string]awsResult{describeAlias: alias, arEncryption: arEncrypted(auditKeyARN)}
		if keyPolicy {
			rs[arKeyPolicy] = arPolicy(t, arKeyReader())
		}

		var out bytes.Buffer

		r := newReport(&out, "t")
		if err := checkReaderKey(testClient(newFakeAWS(t, rs)), r, auditNames(testProject, testRegion, arCaller()), arCaller(), arDoc(t, arKeyReader())); err != nil {
			return out.String(), err
		}

		return out.String(), r.result()
	}

	t.Run("alias の指す鍵の Key Policy を照らす", func(t *testing.T) {
		t.Parallel()

		_, err := run(t, ok(`{"KeyMetadata":{"Arn":"`+auditKeyARN+`","KeyState":"Enabled"}}`), true)
		require.NoError(t, err)
	})

	t.Run("鍵が Enabled でなければ errNG", func(t *testing.T) {
		t.Parallel()

		_, err := run(t, ok(`{"KeyMetadata":{"Arn":"`+auditKeyARN+`","KeyState":"Disabled"}}`), true)
		require.ErrorIs(t, err, errNG)
	})

	for name, alias := range map[string]func(*testing.T) awsResult{
		"alias が無い": func(t *testing.T) awsResult {
			return fail(t, "An error occurred (NotFoundException) when calling the DescribeKey operation: x")
		},
		"KeyMetadata が無い": func(*testing.T) awsResult { return ok(`{}`) },
		"鍵の ARN が接頭辞だけ": func(*testing.T) awsResult {
			return ok(`{"KeyMetadata":{"Arn":"` + strings.TrimSuffix(auditKeyARN, "0000") + `","KeyState":"Enabled"}}`)
		},
		"別のアカウントの鍵": func(*testing.T) awsResult {
			return ok(`{"KeyMetadata":{"Arn":"` + strings.Replace(auditKeyARN, auditLA, arOther, 1) + `","KeyState":"Enabled"}}`)
		},
	} {
		t.Run(name+"なら、Key Policy を読まずに、鍵の行をすべて NG にする", func(t *testing.T) {
			t.Parallel()

			out, err := run(t, alias(t), false)
			require.ErrorIs(t, err, errNG)
			assert.Equal(t, 3, strings.Count(out, "❌"))
		})
	}
	for name, key := range map[string]string{"alias の鍵": describeAlias, "Key Policy": arKeyPolicy} {
		t.Run(name+"を読む権限が無ければ errAWSFailed", func(t *testing.T) {
			t.Parallel()

			rs := arResponses(t)
			rs[key] = fail(t, "An error occurred (AccessDeniedException) when calling the X operation: x")
			_, err := arRun(t, rs)
			require.ErrorIs(t, err, errAWSFailed)
		})
	}
}
