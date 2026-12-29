package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	trailAddr       = "module.security_tooling.module.organization_trail.aws_cloudtrail.this"
	trailOrg        = "data.aws_organizations_organization.this"
	trailManagement = "2222" + "2222" + "2222"
	trailARN        = "arn:aws:cloudtrail:ap-northeast-1:" + trailManagement + ":trail/tabp-organization"
	trailKey        = "arn:aws:kms:ap-northeast-1:" + idMember + ":key/0123abcd-0123-4abc-8def-0123456789ab"
	trailLogGroup   = "arn:aws:logs:ap-northeast-1:" + account + ":log-group:tabp-security-organization-trail:*"
	trailRole       = "arn:aws:iam::" + account + ":role/tabp-security-cloudtrail-logs"
	trailBucket     = "tabp-log-archive-audit"
	trailPlanDone   = `{"@level":"info","type":"change_summary","changes":{"add":2,"change":0,"import":0,"remove":0,"operation":"plan"}}` + "\n"
)

// trailValues は、作成の直後の読み取りに失敗した trail の state の値。arn は読み取りが書くので null。
func trailValues() map[string]any {
	return map[string]any{
		"id": trailARN, "arn": nil, "name": "tabp-organization", "s3_bucket_name": trailBucket, "kms_key_id": trailKey,
		"cloud_watch_logs_group_arn": trailLogGroup, "cloud_watch_logs_role_arn": trailRole,
	}
}

func trailState(t *testing.T, trail map[string]any, extra map[string]map[string]any, tainted ...string) string {
	t.Helper()
	values := map[string]map[string]any{trailOrg: {"master_account_id": trailManagement}, trailAddr: trail}
	for k, v := range extra {
		values[k] = v
	}
	return bpaShow(t, values, tainted...)
}

func trailDeclJSON(t *testing.T, edit func(map[string]any)) string {
	t.Helper()
	pp := map[string]any{
		"trail_recovery":      map[string]any{"root": trailRecoveryRoot, "organization": trailOrg},
		"security_tooling":    map[string]any{"trail": trailAddr},
		"deployment_identity": map[string]any{"organization_trail": map[string]any{"region": "ap-northeast-1", "name": "tabp-organization"}},
	}
	if edit != nil {
		edit(pp)
	}
	raw, err := json.Marshal(map[string]any{"policy_plan": pp})
	require.NoError(t, err)
	return string(raw)
}

// trailDescribe は、describe-trails の応答。edit の値が nil の欄は落とす。
func trailDescribe(t *testing.T, edit map[string]any) string {
	t.Helper()
	trail := map[string]any{
		"Name": "tabp-organization", "TrailARN": trailARN, "HomeRegion": "ap-northeast-1", "S3BucketName": trailBucket, "KmsKeyId": trailKey,
		"CloudWatchLogsLogGroupArn": trailLogGroup, "CloudWatchLogsRoleArn": trailRole, "IsOrganizationTrail": true,
		"IsMultiRegionTrail": true, "IncludeGlobalServiceEvents": true, "LogFileValidationEnabled": true,
	}
	for k, v := range edit {
		if v == nil {
			delete(trail, k)
			continue
		}
		trail[k] = v
	}
	raw, err := json.Marshal(map[string]any{"trailList": []any{trail}})
	require.NoError(t, err)
	return string(raw)
}

func trailPlanned(address, action string) string {
	return `{"@level":"info","type":"planned_change","change":{"resource":{"addr":"` + address + `"},"action":"` + action + `"}}` + "\n"
}

// newTrailFlow は、security の workload root で trail の taint を外す入口の偽の道具。既定では、show の1回目と2回目で trail が
// taint され、3回目で外れ、AWS 側は同じ trail が記録中で、plan はほかの resource の作成だけを持つ。
func newTrailFlow(t *testing.T, knobs map[string]string) (*flow, string) {
	t.Helper()
	f := memberFlow(t, "security", "workload")
	k := map[string]string{
		stepBPAShow + ".1.out":     trailState(t, trailValues(), nil, trailAddr),
		stepBPAShow + ".2.out":     trailState(t, trailValues(), nil, trailAddr),
		stepBPAShow + ".3.out":     trailState(t, trailValues(), nil),
		stepTrailDescribe + ".out": trailDescribe(t, nil),
		stepTrailStatus + ".out":   `{"IsLogging":true}`,
		stepTrailPlan + ".out":     trailPlanned("aws_x.this", "create") + trailPlanDone,
	}
	for name, v := range knobs {
		k[name] = v
	}
	for name, v := range k {
		require.NoError(t, os.WriteFile(filepath.Join(f.k, name), []byte(v), 0o600))
	}
	return f, fileWith(t, trailDeclJSON(t, nil))
}

// trailSteps は、ci.mk の CI_REIMPORT を security の workload root で同じ順に起動し、最初の失敗を返す。
func (f *flow) trailSteps(decl string) error {
	for _, s := range [][]string{
		{"ci-prepare", "-mode", ciModeReimport, "-project", "tabp", "-env", "security", "-root", "workload",
			"-profile", "tabp-security-ci-apply", "-base", f.base, "-header", f.header, "-state", f.state},
		{"ci-init", "-state", f.state},
		{"ci-reimport-targets", "-state", f.state, "-decl", decl},
		{"ci-reimport-check", "-state", f.state},
		{"ci-reimport-import", "-state", f.state, "-decl", decl},
		{"ci-reimport-show", "-state", f.state},
	} {
		if err := f.step(s[0], s[1:]...); err != nil {
			return err
		}
	}
	return nil
}

func assertTrailStateUntouched(t *testing.T, f *flow) {
	t.Helper()
	assert.Empty(t, f.knob("untaint.log"))
	assert.Empty(t, f.callsOf(stepBPAStateRm))
	assert.Empty(t, f.callsOf(stepBPAImport))
}

func Test_trailDecl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの decl.json から、trail の address・名前・リージョンと組織の data source を読む", func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join("..", "..", "..", "conftest", "plan", "decl.json"))
			require.NoError(t, err)
			got, err := trailDecl(raw)
			require.NoError(t, err)
			assert.Equal(t, trailDeclared{address: trailAddr, organization: trailOrg, name: "tabp-organization", region: "ap-northeast-1"}, got)
		})

		t.Run("宣言の data source は、security の workload root に在る", func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join("..", "..", "..", "env", "security", "main.tf"))
			require.NoError(t, err)
			assert.Regexp(t, regexp.MustCompile(`(?m)^data "aws_organizations_organization" "this" \{`), string(raw))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		sub := func(pp map[string]any, key string) map[string]any { return pp[key].(map[string]any) }
		org := func(pp map[string]any) map[string]any {
			return sub(pp, "deployment_identity")["organization_trail"].(map[string]any)
		}
		for name, edit := range map[string]func(map[string]any){
			"trail_recovery が無い": func(pp map[string]any) { delete(pp, "trail_recovery") },
			"root が別の root":      func(pp map[string]any) { sub(pp, "trail_recovery")["root"] = "dev-workload" },
			"organization が resource": func(pp map[string]any) {
				sub(pp, "trail_recovery")["organization"] = "aws_organizations_organization.this"
			},
			"trail が無い":     func(pp map[string]any) { delete(pp, "security_tooling") },
			"trail が別の型":    func(pp map[string]any) { sub(pp, "security_tooling")["trail"] = "module.x.aws_s3_bucket.this" },
			"trail が引用符を持つ": func(pp map[string]any) { sub(pp, "security_tooling")["trail"] = trailAddr + "'" },
			"名前が空":          func(pp map[string]any) { org(pp)["name"] = "" },
			"リージョンの形が違う":    func(pp map[string]any) { org(pp)["region"] = "Tokyo" },
		} {
			t.Run(name+"なら errIdentityDecl", func(t *testing.T) {
				t.Parallel()
				_, err := trailDecl([]byte(trailDeclJSON(t, edit)))
				require.ErrorIs(t, err, errIdentityDecl)
			})
		}

		t.Run("JSON でなければ errIdentityDecl", func(t *testing.T) {
			t.Parallel()
			_, err := trailDecl([]byte("{"))
			require.ErrorIs(t, err, errIdentityDecl)
		})
	})
}

func Test_trailRecoveryFlow(t *testing.T) {
	t.Parallel()

	t.Run("同じ trail が記録中なら、ID で引いて確かめてから trail だけを untaint し、plan が作り直さないことを見る", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, nil)
		require.NoError(t, f.trailSteps(decl))
		assert.Equal(t, "-no-color '"+trailAddr+"'\n", f.knob("untaint.log"))
		inputs := strings.Split(strings.TrimSpace(f.knob("identity.log")), "\n")
		require.Len(t, inputs, 2)
		assert.JSONEq(t, `{"trailNameList":["`+trailARN+`"]}`, inputs[0])
		assert.JSONEq(t, `{"Name":"`+trailARN+`"}`, inputs[1])
		assert.Len(t, f.callsOf(stepTrailPlan), 1)
		assert.Empty(t, f.callsOf(stepCIApply))
		assert.Empty(t, f.callsOf(stepBPADescribe))
		assertNoSecrets(t, f.stdout.String(), trailManagement, trailBucket, trailKey, account)
	})

	t.Run("state の arn が読めていて id と同じでも、同じように外す", func(t *testing.T) {
		t.Parallel()
		v := trailValues()
		v["arn"] = trailARN
		f, decl := newTrailFlow(t, map[string]string{
			stepBPAShow + ".1.out": trailState(t, v, nil, trailAddr),
			stepBPAShow + ".2.out": trailState(t, v, nil, trailAddr),
			stepBPAShow + ".3.out": trailState(t, v, nil),
		})
		require.NoError(t, f.trailSteps(decl))
		assert.Equal(t, "-no-color '"+trailAddr+"'\n", f.knob("untaint.log"))
	})

	t.Run("VPC Block Public Access も taint されていれば、trail だけを外し、残りの起動を促す", func(t *testing.T) {
		t.Parallel()
		bpa := map[string]map[string]any{bpaAddress("us-west-2"): bpaValues("us-west-2", "us-west-2", bpaMode)}
		f, decl := newTrailFlow(t, map[string]string{
			stepBPAShow + ".1.out": trailState(t, trailValues(), bpa, trailAddr, bpaAddress("us-west-2")),
			stepBPAShow + ".2.out": trailState(t, trailValues(), bpa, trailAddr, bpaAddress("us-west-2")),
			stepBPAShow + ".3.out": trailState(t, trailValues(), bpa, bpaAddress("us-west-2")),
		})
		require.NoError(t, f.trailSteps(decl))
		assert.Equal(t, "-no-color '"+trailAddr+"'\n", f.knob("untaint.log"))
		assert.Empty(t, f.callsOf(stepBPAStateRm))
		assert.Empty(t, f.callsOf(stepBPAImport))
		assert.Contains(t, f.stdout.String(), "VPC Block Public Access の 1 region は、もう一度起動して取り込み直してください")
	})

	t.Run("trail が taint されていなければ、ほかの taint が在っても VPC Block Public Access だけを取り込み直す", func(t *testing.T) {
		t.Parallel()
		bpa := map[string]map[string]any{bpaAddress("us-west-2"): bpaValues("us-west-2", "us-west-2", bpaMode), "aws_x.this": {}}
		tainted := trailState(t, trailValues(), bpa, bpaAddress("us-west-2"), "aws_x.this")
		f, decl := newTrailFlow(t, map[string]string{
			stepBPAShow + ".1.out":    tainted,
			stepBPAShow + ".2.out":    tainted,
			stepBPAShow + ".3.out":    trailState(t, trailValues(), bpa, "aws_x.this"),
			stepBPADescribe + ".out":  bpaDescribe(account, "us-west-2", bpaMode, bpaComplete),
			stepBPAStateList + ".out": bpaAddress("us-west-2") + "\n",
		})
		require.NoError(t, f.trailSteps(decl))
		assert.Empty(t, f.knob("untaint.log"))
		assert.Len(t, f.callsOf(stepBPAImport), 1)
		assert.Empty(t, f.callsOf(stepTrailDescribe))
		assert.Empty(t, f.callsOf(stepTrailPlan))
	})

	t.Run("taint が無ければ、AWS の trail を読まず state も変えない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{stepBPAShow + ".1.out": trailState(t, trailValues(), nil)})
		require.NoError(t, f.trailSteps(decl))
		assertTrailStateUntouched(t, f)
		assert.Empty(t, f.callsOf(stepTrailDescribe))
	})
}

func Test_trailRecoveryFlow_targets_failure(t *testing.T) {
	t.Parallel()

	t.Run("宣言の外の taint が在れば、address を出さずに止め、state を変えない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{
			stepBPAShow + ".1.out": trailState(t, trailValues(), map[string]map[string]any{"aws_x.this": {}}, trailAddr, "aws_x.this"),
		})
		err := f.trailSteps(decl)
		require.ErrorIs(t, err, errIdentityOutside)
		assert.NotContains(t, err.Error(), "aws_x")
		assertTrailStateUntouched(t, f)
	})

	t.Run("-decl が無ければ errUsage で、state を変えない", func(t *testing.T) {
		t.Parallel()
		f, _ := newTrailFlow(t, nil)
		require.ErrorIs(t, f.trailSteps(""), errUsage)
		assertTrailStateUntouched(t, f)
	})

	for name, edit := range map[string]func(map[string]any){
		"id が無い":               func(v map[string]any) { delete(v, "id") },
		"id が名前":               func(v map[string]any) { v["id"] = "tabp-organization" },
		"id が security のアカウント": func(v map[string]any) { v["id"] = strings.Replace(trailARN, trailManagement, account, 1) },
		"id が別のリージョン":          func(v map[string]any) { v["id"] = strings.Replace(trailARN, "ap-northeast-1", "us-east-1", 1) },
		"arn が id と違う":         func(v map[string]any) { v["arn"] = trailARN + "x" },
		"arn が文字列でない":          func(v map[string]any) { v["arn"] = 1 },
		"name が違う":             func(v map[string]any) { v["name"] = "x" },
		"Bucket が無い":           func(v map[string]any) { delete(v, "s3_bucket_name") },
		"鍵が無い":                 func(v map[string]any) { v["kms_key_id"] = nil },
		"Log Group が末尾の * を持たない": func(v map[string]any) {
			v["cloud_watch_logs_group_arn"] = strings.TrimSuffix(trailLogGroup, ":*")
		},
		"role が空": func(v map[string]any) { v["cloud_watch_logs_role_arn"] = "" },
	} {
		t.Run("state の "+name+"なら errIdentityState で、AWS の trail を読まず state も変えない", func(t *testing.T) {
			t.Parallel()
			v := trailValues()
			edit(v)
			f, decl := newTrailFlow(t, map[string]string{stepBPAShow + ".1.out": trailState(t, v, nil, trailAddr)})
			err := f.trailSteps(decl)
			require.ErrorIs(t, err, errIdentityState)
			assertNoSecrets(t, err.Error(), trailManagement, account)
			assert.Empty(t, f.callsOf(stepTrailDescribe))
			assertTrailStateUntouched(t, f)
		})
	}

	for name, org := range map[string]map[string]any{
		"無い":          {},
		"root のアカウント": {"master_account_id": account},
	} {
		t.Run("state の管理アカウントが"+name+"なら errIdentityState", func(t *testing.T) {
			t.Parallel()
			f, decl := newTrailFlow(t, map[string]string{
				stepBPAShow + ".1.out": trailState(t, trailValues(), map[string]map[string]any{trailOrg: org}, trailAddr),
			})
			require.ErrorIs(t, f.trailSteps(decl), errIdentityState)
			assertTrailStateUntouched(t, f)
		})
	}

	t.Run("宣言のリージョンが root のリージョンと違えば errIdentityState", func(t *testing.T) {
		t.Parallel()
		f, _ := newTrailFlow(t, nil)
		decl := fileWith(t, trailDeclJSON(t, func(pp map[string]any) {
			pp["deployment_identity"] = map[string]any{"organization_trail": map[string]any{"region": "us-east-1", "name": "tabp-organization"}}
		}))
		require.ErrorIs(t, f.trailSteps(decl), errIdentityState)
		assertTrailStateUntouched(t, f)
	})
}

func Test_trailRecoveryFlow_failure(t *testing.T) {
	t.Parallel()

	moved := trailValues()
	moved["s3_bucket_name"] = "other"
	for name, c := range map[string]struct {
		knobs map[string]string
		want  error
	}{
		"AWS の trail を読めない":    {map[string]string{stepTrailDescribe + ".rc": "1"}, errIdentityAWS},
		"記録の状態を読めない":           {map[string]string{stepTrailStatus + ".rc": "1"}, errIdentityAWS},
		"記録していない":              {map[string]string{stepTrailStatus + ".out": `{"IsLogging":false}`}, errIdentityMismatch},
		"確かめた後に taint が消えた":    {map[string]string{stepBPAShow + ".2.out": trailState(t, trailValues(), nil)}, errBPAMoved},
		"確かめた後に state の値が変わった": {map[string]string{stepBPAShow + ".2.out": trailState(t, moved, nil, trailAddr)}, errBPAMoved},
		"確かめ直しの state を読めない":   {map[string]string{stepBPAShow + ".2.rc": "1"}, errBPATerraform},
		"確かめ直しの state の形が読めない": {map[string]string{stepBPAShow + ".2.out": "x"}, errBPAShow},
	} {
		t.Run(name+"なら、state を変えずに止める", func(t *testing.T) {
			t.Parallel()
			f, decl := newTrailFlow(t, c.knobs)
			require.ErrorIs(t, f.trailSteps(decl), c.want)
			assertTrailStateUntouched(t, f)
		})
	}

	t.Run("untaint が落ちれば errBPATerraform で、plan しない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{stepIdentityUntaint + ".rc": "1"})
		require.ErrorIs(t, f.trailSteps(decl), errBPATerraform)
		assert.Empty(t, f.callsOf(stepTrailPlan))
	})

	after := trailValues()
	after["id"] = trailARN + "x"
	for name, show := range map[string]string{
		"taint が残る":  trailState(t, trailValues(), nil, trailAddr),
		"id が変わる":    trailState(t, after, nil),
		"trail が消える": bpaShow(t, map[string]map[string]any{trailOrg: {"master_account_id": trailManagement}}),
	} {
		t.Run("外した後の state で"+name+"なら errIdentityState", func(t *testing.T) {
			t.Parallel()
			f, decl := newTrailFlow(t, map[string]string{stepBPAShow + ".3.out": show})
			require.ErrorIs(t, f.trailSteps(decl), errIdentityState)
		})
	}

	t.Run("外した後の plan が trail を作り直すなら errTrailPlan", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{stepTrailPlan + ".out": trailPlanned(trailAddr, "replace") + trailPlanDone})
		require.ErrorIs(t, f.trailSteps(decl), errTrailPlan)
	})

	t.Run("外した後の plan が落ちれば errTrailPlan で、公開の面に値を出さず、全文には残す", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{
			stepTrailPlan + ".rc":  "1",
			stepTrailPlan + ".out": `{"@level":"error","type":"diagnostic","diagnostic":{"severity":"error","summary":"reading ` + trailARN + `","detail":"","address":"` + trailAddr + `"}}` + "\n",
		})
		err := f.trailSteps(decl)
		require.ErrorIs(t, err, errTrailPlan)
		require.ErrorIs(t, err, errBPATerraform)
		assertNoSecrets(t, f.stdout.String()+err.Error(), trailManagement)
		full, rerr := os.ReadFile(f.ciState().Out)
		require.NoError(t, rerr)
		assert.Contains(t, string(full), trailARN)
	})
}

func Test_trailReady(t *testing.T) {
	t.Parallel()

	target := trailTarget{Address: trailAddr, ID: trailARN, Name: "tabp-organization", Region: "ap-northeast-1", Management: trailManagement,
		Bucket: trailBucket, Key: trailKey, LogGroup: trailLogGroup, Role: trailRole}
	const logging = `{"IsLogging":true}`

	t.Run("すべて一致し記録中なら nil", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, trailReady([]byte(trailDescribe(t, nil)), []byte(logging), target))
	})

	for field, c := range map[string]struct {
		label string
		other any
	}{
		"Name":                       {"名前", "other"},
		"TrailARN":                   {"ARN", "other"},
		"HomeRegion":                 {"リージョン", "other"},
		"S3BucketName":               {"Bucket", "other"},
		"KmsKeyId":                   {"鍵", "other"},
		"CloudWatchLogsLogGroupArn":  {"Log Group", strings.TrimSuffix(trailLogGroup, ":*")},
		"CloudWatchLogsRoleArn":      {"role", "other"},
		"IsOrganizationTrail":        {"組織の trail", false},
		"IsMultiRegionTrail":         {"全リージョン", false},
		"IncludeGlobalServiceEvents": {"グローバルのイベント", false},
		"LogFileValidationEnabled":   {"ログの検証", false},
	} {
		t.Run(field+" が欠けるか違えば、その欄の名前だけを出して errIdentityMismatch", func(t *testing.T) {
			t.Parallel()
			for _, v := range []any{nil, c.other} {
				err := trailReady([]byte(trailDescribe(t, map[string]any{field: v})), []byte(logging), target)
				require.ErrorIs(t, err, errIdentityMismatch)
				assert.Contains(t, err.Error(), trailLabel+": "+c.label)
				assert.NotContains(t, err.Error(), "・")
				assertNoSecrets(t, err.Error(), trailManagement, trailBucket)
			}
		})
	}

	for name, c := range map[string][2]string{
		"describe が JSON でない":    {"x", logging},
		"trail が0件":              {`{"trailList":[]}`, logging},
		"trail が2件":              {`{"trailList":[{},{}]}`, logging},
		"status が JSON でない":      {trailDescribe(t, nil), "x"},
		"status に IsLogging が無い": {trailDescribe(t, nil), "{}"},
	} {
		t.Run(name+"なら errIdentityAWS", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, trailReady([]byte(c[0]), []byte(c[1]), target), errIdentityAWS)
		})
	}
}

func Test_trailPlanKeeps(t *testing.T) {
	t.Parallel()

	for name, plan := range map[string]string{
		"変更が無い": trailPlanDone,
		"ほかの resource の作成と置き換え": trailPlanned("aws_x.this", "create") + trailPlanned("aws_y.this", "replace") + trailPlanDone,
		"trail の更新": trailPlanned(trailAddr, "update") + trailPlanDone,
		"trail の drift": `{"@level":"info","type":"resource_drift","change":{"resource":{"addr":"` + trailAddr + `"},"action":"delete"}}` + "\n" +
			trailPlanDone,
	} {
		t.Run(name+"なら nil", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, trailPlanKeeps([]byte(plan), trailAddr))
		})
	}

	bad := map[string]string{
		"空の stream":              "",
		"change_summary が無い":     trailPlanned("aws_x.this", "create"),
		"change_summary が2つ":     trailPlanDone + trailPlanDone,
		"change_summary が apply": strings.Replace(trailPlanDone, `"plan"`, `"apply"`, 1),
		"読めない行が在る":               "broken\n" + trailPlanDone,
		"address の無い変更が在る":       `{"@level":"info","type":"planned_change","change":{"action":"create"}}` + "\n" + trailPlanDone,
		"trail が別の address へ移る": `{"@level":"info","type":"planned_change","change":{"resource":{"addr":"aws_cloudtrail.x"},"previous_resource":{"addr":"` +
			trailAddr + `"},"action":"move"}}` + "\n" + trailPlanDone,
	}
	for _, action := range []string{"create", "delete", "replace", "remove", "import", "move", "unknown", ""} {
		bad["trail の操作が「"+action+"」"] = trailPlanned(trailAddr, action) + trailPlanDone
	}
	for name, plan := range bad {
		t.Run(name+"なら errTrailPlan", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, trailPlanKeeps([]byte(plan), trailAddr), errTrailPlan)
		})
	}
}
