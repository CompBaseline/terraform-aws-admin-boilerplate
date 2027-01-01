package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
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
)

// trailSummary は、plan の stream の最後の件数の行。
func trailSummary(imported, add, change, remove int) string {
	return fmt.Sprintf(`{"@level":"info","type":"change_summary","changes":{"add":%d,"change":%d,"import":%d,"remove":%d,"operation":"plan"}}`+"\n",
		add, change, imported, remove)
}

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
		stepTrailPlan + ".out":     trailPlanned("aws_x.this", "create") + trailSummary(0, 1, 0, 0),
	}
	for name, v := range knobs {
		k[name] = v
	}
	for name, v := range k {
		require.NoError(t, os.WriteFile(filepath.Join(f.k, name), []byte(v), 0o600))
	}
	return f, fileWith(t, trailDeclJSON(t, nil))
}

func (f *flow) trailPrepare() error {
	if err := f.step("ci-prepare", "-mode", ciModeReimport, "-project", "tabp", "-env", "security", "-root", "workload",
		"-profile", "tabp-security-ci-apply", "-base", f.base, "-header", f.header, "-state", f.state); err != nil {
		return err
	}
	return f.step("ci-init", "-state", f.state)
}

// trailSteps は、ci.mk の CI_REIMPORT を security の workload root で同じ順に起動し、最初の失敗を返す。
func (f *flow) trailSteps(decl string) error {
	if err := f.trailPrepare(); err != nil {
		return err
	}
	for _, s := range [][]string{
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

// trailCalls は、trail を扱う段だけを、起動した順に返す。
func (f *flow) trailCalls() []string {
	var got []string
	for line := range strings.SplitSeq(f.knob("calls.log"), "\n") {
		step, _, _ := strings.Cut(line, " ")
		if slices.Contains([]string{stepBPAShow, stepTrailDescribe, stepTrailStatus, stepIdentityUntaint, stepTrailPlan}, step) {
			got = append(got, step)
		}
	}
	return got
}

// assertTrailOnlyUntainted は、taint を1度外した後に、state をほかの形で書き換えていないこと。
func assertTrailOnlyUntainted(t *testing.T, f *flow) {
	t.Helper()
	assert.Len(t, f.callsOf(stepIdentityUntaint), 1)
	assert.Empty(t, f.callsOf(stepBPAStateRm))
	assert.Empty(t, f.callsOf(stepBPAImport))
	assert.Empty(t, f.callsOf(stepCIApply))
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
			pending, err := pendingenvs.Read(os.ReadFile, os.ReadDir, repoTop)
			require.NoError(t, err)
			if slices.Contains(pending.Unplaced, "security") {
				t.Skip("security を立ち上げる前の木には、照合する workload root が無い")
			}
			decl, err := os.ReadFile(filepath.Join("..", "..", "..", "conftest", "plan", "decl.json"))
			require.NoError(t, err)
			got, err := trailDecl(decl)
			require.NoError(t, err)
			parts := strings.Split(got.organization, ".")
			require.Len(t, parts, 3)
			raw, err := os.ReadFile(filepath.Join("..", "..", "..", "env", "security", "main.tf"))
			require.NoError(t, err)
			assert.Regexp(t, regexp.MustCompile(fmt.Sprintf(`(?m)^data %q %q \{`, parts[1], parts[2])), string(raw))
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

func Test_trailTargetOf(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ partition, region string }{
		"aws":    {"aws", "ap-northeast-1"},
		"aws-cn": {"aws-cn", "cn-north-1"},
	} {
		t.Run(name+" の trail の値を、state から欄ごとに読む", func(t *testing.T) {
			t.Parallel()
			id := fmt.Sprintf("arn:%s:cloudtrail:%s:%s:trail/other-name", c.partition, c.region, trailManagement)
			values := map[string]bpaShown{
				trailOrg: {Values: map[string]any{"master_account_id": trailManagement}},
				trailAddr: {Values: map[string]any{
					"id": id, "arn": id, "name": "other-name", "s3_bucket_name": "b", "kms_key_id": "k",
					"cloud_watch_logs_group_arn": "g:*", "cloud_watch_logs_role_arn": "r",
				}, Tainted: true},
			}
			got, err := trailTargetOf(ciState{Account: account, Region: c.region},
				trailDeclared{address: trailAddr, organization: trailOrg, name: "other-name", region: c.region}, values)
			require.NoError(t, err)
			assert.Equal(t, &trailTarget{Address: trailAddr, ID: id, ARN: id, Name: "other-name", Region: c.region, Management: trailManagement,
				Bucket: "b", Key: "k", LogGroup: "g:*", Role: "r"}, got)
		})
	}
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
		assert.Equal(t, []string{stepBPAShow, stepTrailDescribe, stepTrailStatus, stepBPAShow, stepIdentityUntaint, stepBPAShow, stepTrailPlan}, f.trailCalls())
		assert.Empty(t, f.callsOf(stepCIApply))
		assert.Empty(t, f.callsOf(stepBPADescribe))
		for _, step := range []string{stepTrailDescribe, stepTrailStatus} {
			calls := f.callsOf(step)
			require.Len(t, calls, 1)
			assert.Contains(t, calls[0], "profile=tabp-security-ci-apply region=ap-northeast-1 ")
		}
		assertNoSecrets(t, f.stdout.String(), trailManagement, trailBucket, trailKey, account)
	})

	for name, arn := range map[string]string{"id と同じ": trailARN, "空の文字列": ""} {
		t.Run("state の arn が"+name+"でも、同じように外す", func(t *testing.T) {
			t.Parallel()
			v := trailValues()
			v["arn"] = arn
			f, decl := newTrailFlow(t, map[string]string{
				stepBPAShow + ".1.out": trailState(t, v, nil, trailAddr),
				stepBPAShow + ".2.out": trailState(t, v, nil, trailAddr),
				stepBPAShow + ".3.out": trailState(t, v, nil),
			})
			require.NoError(t, f.trailSteps(decl))
			assert.Equal(t, "-no-color '"+trailAddr+"'\n", f.knob("untaint.log"))
		})
	}

	t.Run("同じ state のファイルで対象を求め直すと、前の trail の対象は残らない", func(t *testing.T) {
		t.Parallel()
		bpa := map[string]map[string]any{bpaAddress("us-west-2"): bpaValues("us-west-2", "us-west-2", bpaMode)}
		f, decl := newTrailFlow(t, map[string]string{
			stepBPAShow + ".2.out": trailState(t, trailValues(), bpa, bpaAddress("us-west-2")),
		})
		require.NoError(t, f.trailPrepare())
		require.NoError(t, f.step("ci-reimport-targets", "-state", f.state, "-decl", decl))
		require.NotNil(t, f.ciState().TrailTarget)
		require.NoError(t, f.step("ci-reimport-targets", "-state", f.state, "-decl", decl))
		assert.Nil(t, f.ciState().TrailTarget)
		assert.Equal(t, []string{"us-west-2"}, f.ciState().BPARegions)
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

	t.Run("trail がまだ state に無ければ、VPC Block Public Access だけを対象にする", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{
			stepBPAShow + ".1.out": bpaShow(t, map[string]map[string]any{bpaAddress("us-west-2"): bpaValues("us-west-2", "us-west-2", bpaMode)}, bpaAddress("us-west-2")),
		})
		require.NoError(t, f.trailPrepare())
		require.NoError(t, f.step("ci-reimport-targets", "-state", f.state, "-decl", decl))
		assert.Nil(t, f.ciState().TrailTarget)
		assert.Equal(t, []string{"us-west-2"}, f.ciState().BPARegions)
	})

	t.Run("taint が無ければ、AWS の trail を読まず state も変えない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{stepBPAShow + ".1.out": trailState(t, trailValues(), nil)})
		require.NoError(t, f.trailSteps(decl))
		assertTrailStateUntouched(t, f)
		assert.Empty(t, f.callsOf(stepTrailDescribe))
	})
}

func Test_trailReadTarget(t *testing.T) {
	t.Parallel()

	t.Run("宣言の外の taint が在れば、address を出さずに止め、state を変えない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{
			stepBPAShow + ".1.out": trailState(t, trailValues(), map[string]map[string]any{"aws_x.this": {}, "aws_y.this": {}}, trailAddr, "aws_x.this", "aws_y.this"),
		})
		err := f.trailSteps(decl)
		require.ErrorIs(t, err, errIdentityOutside)
		assert.Contains(t, err.Error(), "2 件")
		assertNoSecrets(t, f.stdout.String()+err.Error(), "aws_x", "aws_y")
		assertTrailStateUntouched(t, f)
	})

	t.Run("VPC Block Public Access の taint が混ざっていても、宣言の外の taint で止める", func(t *testing.T) {
		t.Parallel()
		extra := map[string]map[string]any{bpaAddress("us-west-2"): bpaValues("us-west-2", "us-west-2", bpaMode), "aws_x.this": {}}
		f, decl := newTrailFlow(t, map[string]string{
			stepBPAShow + ".1.out": trailState(t, trailValues(), extra, trailAddr, bpaAddress("us-west-2"), "aws_x.this"),
		})
		err := f.trailSteps(decl)
		require.ErrorIs(t, err, errIdentityOutside)
		assert.Contains(t, err.Error(), "1 件")
		assertTrailStateUntouched(t, f)
	})

	t.Run("宣言の形が違えば errIdentityDecl で、対象が無いものとして進まない", func(t *testing.T) {
		t.Parallel()
		f, _ := newTrailFlow(t, nil)
		decl := fileWith(t, trailDeclJSON(t, func(pp map[string]any) { delete(pp, "trail_recovery") }))
		require.ErrorIs(t, f.trailSteps(decl), errIdentityDecl)
		require.ErrorIs(t, f.step("ci-reimport-check", "-state", f.state), errReimportNotReady)
		assertTrailStateUntouched(t, f)
	})

	t.Run("-decl が無ければ errUsage で、state を変えない", func(t *testing.T) {
		t.Parallel()
		f, _ := newTrailFlow(t, nil)
		require.ErrorIs(t, f.trailSteps(""), errUsage)
		assertTrailStateUntouched(t, f)
	})

	t.Run("宣言のファイルが無ければ errIdentityDecl で、state を変えない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, nil)
		require.ErrorIs(t, f.trailSteps(decl+".absent"), errIdentityDecl)
		assertTrailStateUntouched(t, f)
	})

	for name, edit := range map[string]func(map[string]any){
		"id が無い":               func(v map[string]any) { delete(v, "id") },
		"id が名前":               func(v map[string]any) { v["id"] = "tabp-organization" },
		"id が security のアカウント": func(v map[string]any) { v["id"] = strings.Replace(trailARN, trailManagement, account, 1) },
		"id が別のリージョン":          func(v map[string]any) { v["id"] = strings.Replace(trailARN, "ap-northeast-1", "us-east-1", 1) },
		"id が別の名前の trail":      func(v map[string]any) { v["id"] = trailARN + "-other" },
		"id が別のサービス":           func(v map[string]any) { v["id"] = strings.Replace(trailARN, ":cloudtrail:", ":cloudtrail-x:", 1) },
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

	// id は同じ値から組み直し、狙った条件だけが成り立たない入力にする。
	for name, management := range map[string]string{
		"無い":          "",
		"root のアカウント": account,
		"11桁":         trailManagement[:11],
		"数字でない文字を含む":  trailManagement[:11] + "x",
	} {
		t.Run("state の管理アカウントが"+name+"なら errIdentityState", func(t *testing.T) {
			t.Parallel()
			v := trailValues()
			v["id"] = strings.Replace(trailARN, trailManagement, management, 1)
			f, decl := newTrailFlow(t, map[string]string{
				stepBPAShow + ".1.out": trailState(t, v, map[string]map[string]any{trailOrg: {"master_account_id": management}}, trailAddr),
			})
			err := f.trailSteps(decl)
			require.ErrorIs(t, err, errIdentityState)
			assert.Contains(t, err.Error(), "管理アカウント")
			assertTrailStateUntouched(t, f)
		})
	}

	t.Run("宣言のリージョンが root のリージョンと違えば errIdentityState", func(t *testing.T) {
		t.Parallel()
		v := trailValues()
		v["id"] = strings.Replace(trailARN, "ap-northeast-1", "us-east-1", 1)
		f, _ := newTrailFlow(t, map[string]string{stepBPAShow + ".1.out": trailState(t, v, nil, trailAddr)})
		decl := fileWith(t, trailDeclJSON(t, func(pp map[string]any) {
			pp["deployment_identity"] = map[string]any{"organization_trail": map[string]any{"region": "us-east-1", "name": "tabp-organization"}}
		}))
		err := f.trailSteps(decl)
		require.ErrorIs(t, err, errIdentityState)
		assert.Contains(t, err.Error(), "リージョン")
		assertTrailStateUntouched(t, f)
	})
}

func Test_trailCheckTarget(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		knobs map[string]string
		want  error
	}{
		"AWS の trail を読めない": {map[string]string{stepTrailDescribe + ".rc": "1"}, errIdentityAWS},
		"記録の状態を読めない":        {map[string]string{stepTrailStatus + ".rc": "1"}, errIdentityAWS},
		"記録していない":           {map[string]string{stepTrailStatus + ".out": `{"IsLogging":false}`}, errIdentityMismatch},
	} {
		t.Run(name+"なら、state を変えずに止める", func(t *testing.T) {
			t.Parallel()
			f, decl := newTrailFlow(t, c.knobs)
			require.ErrorIs(t, f.trailSteps(decl), c.want)
			assertTrailStateUntouched(t, f)
		})
	}

	t.Run("AWS の trail が別のものなら、次の段を単独で起動しても taint を外さない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{stepTrailDescribe + ".out": trailDescribe(t, map[string]any{"TrailARN": trailARN + "x"})})
		require.ErrorIs(t, f.trailSteps(decl), errIdentityMismatch)
		require.ErrorIs(t, f.step("ci-reimport-import", "-state", f.state, "-decl", decl), errReimportNotReady)
		assertTrailStateUntouched(t, f)
	})

	t.Run("trail を読めなければ、記録の状態を読まない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{stepTrailDescribe + ".rc": "1"})
		require.ErrorIs(t, f.trailSteps(decl), errIdentityAWS)
		assert.Empty(t, f.callsOf(stepTrailStatus))
	})
}

func Test_trailUntaint(t *testing.T) {
	t.Parallel()

	moved := trailValues()
	moved["s3_bucket_name"] = "other"
	for name, c := range map[string]struct {
		knobs map[string]string
		want  error
	}{
		"確かめた後に taint が消えた":    {map[string]string{stepBPAShow + ".2.out": trailState(t, trailValues(), nil)}, errBPAMoved},
		"確かめた後に state の値が変わった": {map[string]string{stepBPAShow + ".2.out": trailState(t, moved, nil, trailAddr)}, errBPAMoved},
		"確かめた後に宣言の外の taint が増えた": {map[string]string{
			stepBPAShow + ".2.out": trailState(t, trailValues(), map[string]map[string]any{"aws_x.this": {}}, trailAddr, "aws_x.this"),
		}, errIdentityOutside},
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
}

func Test_trailVerify(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		knobs map[string]string
		want  error
	}{
		"読めない":   {map[string]string{stepBPAShow + ".3.rc": "1"}, errBPATerraform},
		"形が読めない": {map[string]string{stepBPAShow + ".3.out": "x"}, errBPAShow},
	} {
		t.Run("外した後の state を"+name+"なら、plan しない", func(t *testing.T) {
			t.Parallel()
			f, decl := newTrailFlow(t, c.knobs)
			require.ErrorIs(t, f.trailSteps(decl), c.want)
			assertTrailOnlyUntainted(t, f)
			assert.Empty(t, f.callsOf(stepTrailPlan))
		})
	}

	after := trailValues()
	after["id"] = trailARN + "x"
	arnMoved := trailValues()
	arnMoved["arn"] = trailARN + "x"
	for name, show := range map[string]string{
		"taint が残る":  trailState(t, trailValues(), nil, trailAddr),
		"id が変わる":    trailState(t, after, nil),
		"arn だけが変わる": trailState(t, arnMoved, nil),
		"trail が消える": bpaShow(t, map[string]map[string]any{trailOrg: {"master_account_id": trailManagement}}),
	} {
		t.Run("外した後の state で"+name+"なら errIdentityState", func(t *testing.T) {
			t.Parallel()
			f, decl := newTrailFlow(t, map[string]string{stepBPAShow + ".3.out": show})
			require.ErrorIs(t, f.trailSteps(decl), errIdentityState)
			assert.Empty(t, f.callsOf(stepTrailPlan))
		})
	}

	t.Run("外した後の plan が trail を作り直すなら errTrailPlan で、state をそれ以上変えない", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{stepTrailPlan + ".out": trailPlanned(trailAddr, "replace") + trailSummary(0, 1, 0, 1)})
		require.ErrorIs(t, f.trailSteps(decl), errTrailPlan)
		assertTrailOnlyUntainted(t, f)
	})

	t.Run("外した後の plan が通っても、stream の値は全文にだけ残す", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{
			stepTrailPlan + ".out": trailSummary(0, 0, 0, 0) + `{"@level":"info","type":"outputs","outputs":{"x":{"value":"only-in-private"}}}` + "\n",
		})
		require.NoError(t, f.trailSteps(decl))
		assert.NotContains(t, f.stdout.String(), "only-in-private")
		full, err := os.ReadFile(f.ciState().Out)
		require.NoError(t, err)
		assert.Contains(t, string(full), "only-in-private")
	})

	t.Run("外した後の plan が落ちれば errTrailPlan で、公開の面に値を出さず、全文には残す", func(t *testing.T) {
		t.Parallel()
		f, decl := newTrailFlow(t, map[string]string{
			stepTrailPlan + ".rc": "1",
			stepTrailPlan + ".out": `{"@level":"error","type":"diagnostic","diagnostic":{"severity":"error","summary":"reading ` + trailARN + `","detail":"","address":"` + trailAddr + `"}}` + "\n" +
				`{"@level":"error","type":"diagnostic","diagnostic":{"severity":"error","summary":"reading ` + trailARN + `","detail":""}}` + "\n",
		})
		err := f.trailSteps(decl)
		require.ErrorIs(t, err, errTrailPlan)
		require.ErrorIs(t, err, errBPATerraform)
		assertNoSecrets(t, f.stdout.String()+err.Error(), trailManagement)
		assert.Contains(t, f.stdout.String(), "診断: masked=1\n")
		assertTrailOnlyUntainted(t, f)
		full, rerr := os.ReadFile(f.ciState().Out)
		require.NoError(t, rerr)
		assert.Contains(t, string(full), trailARN)
	})
}

func Test_trailPlanLine(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		line string
		want trailPlanCounts
	}{
		"変更でない行": {trailSummary(1, 2, 3, 4), trailPlanCounts{}},
		"作成":     {trailPlanned("aws_x.this", "create"), trailPlanCounts{0, 1, 0, 0}},
		"更新":     {trailPlanned(trailAddr, "update"), trailPlanCounts{0, 0, 1, 0}},
		"削除":     {trailPlanned("aws_x.this", "delete"), trailPlanCounts{0, 0, 0, 1}},
		"作り直しは作成と削除の両方":       {trailPlanned("aws_x.this", "replace"), trailPlanCounts{0, 1, 0, 1}},
		"変更の無い trail":         {trailPlanned(trailAddr, "noop"), trailPlanCounts{}},
		"取り込みを伴う更新は両方":        {`{"type":"planned_change","change":{"resource":{"addr":"aws_x.this"},"action":"update","importing":{"id":"x"}}}`, trailPlanCounts{1, 0, 1, 0}},
		"importing が null の行": {`{"type":"planned_change","change":{"resource":{"addr":"aws_x.this"},"action":"noop","importing":null}}`, trailPlanCounts{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := trailPlanLine([]byte(c.line), trailAddr)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	for name, line := range map[string]string{
		"JSON でない行":       "x",
		"address の無い変更":   `{"type":"planned_change","change":{"action":"create"}}`,
		"知らない操作":          trailPlanned("aws_x.this", "x"),
		"trail の作り直し":     trailPlanned(trailAddr, "replace"),
		"trail からの移動での削除": `{"type":"planned_change","change":{"resource":{"addr":"aws_x.this"},"previous_resource":{"addr":"` + trailAddr + `"},"action":"delete"}}`,
	} {
		t.Run(name+"なら errTrailPlan", func(t *testing.T) {
			t.Parallel()
			_, err := trailPlanLine([]byte(line), trailAddr)
			require.ErrorIs(t, err, errTrailPlan)
		})
	}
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

	const imported = `{"@level":"info","type":"planned_change","change":{"resource":{"addr":"aws_z.this"},"action":"import","importing":{"id":"z"}}}` + "\n"
	for name, plan := range map[string]string{
		"変更が無い": trailSummary(0, 0, 0, 0),
		"ほかの resource の作成・置き換え・削除・取り込み・読み取り": trailPlanned("aws_x.this", "create") + trailPlanned("aws_y.this", "replace") +
			trailPlanned("aws_w.this", "delete") + imported + trailPlanned("data.aws_v.this", "read") + trailSummary(1, 2, 0, 2),
		"trail の更新": trailPlanned(trailAddr, "update") + trailSummary(0, 0, 1, 0),
		"ほかの resource の移動と、取り込みを伴う更新": `{"@level":"info","type":"planned_change","change":{"resource":{"addr":"aws_x.b"},"previous_resource":{"addr":"aws_x.a"},"action":"move"}}` + "\n" +
			`{"@level":"info","type":"planned_change","change":{"resource":{"addr":"aws_y.this"},"action":"update","importing":{"id":"y"}}}` + "\n" + trailSummary(1, 0, 1, 0),
		"trail の noop": trailPlanned(trailAddr, "noop") + trailSummary(0, 0, 0, 0),
		"trail の drift": `{"@level":"info","type":"resource_drift","change":{"resource":{"addr":"` + trailAddr + `"},"action":"delete"}}` + "\n" +
			trailSummary(0, 0, 0, 0),
	} {
		t.Run(name+"なら nil", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, trailPlanKeeps([]byte(plan), trailAddr))
		})
	}

	none := trailSummary(0, 0, 0, 0)
	bad := map[string]string{
		"空の stream":              "",
		"change_summary が無い":     trailPlanned("aws_x.this", "create"),
		"change_summary が2つ":     none + none,
		"change_summary が apply": strings.Replace(none, `"plan"`, `"apply"`, 1),
		"change_summary の件数が欠ける": strings.Replace(none, `"remove":0,`, "", 1),
		"作成の件数だけ在って変更の行が無い":      trailSummary(0, 1, 0, 0),
		"置き換えの件数だけ在って変更の行が無い":    trailSummary(0, 1, 0, 1),
		"変更の行だけ在って件数が0":          trailPlanned("aws_x.this", "create") + none,
		"取り込みの件数だけ在って行が無い":       trailSummary(1, 0, 0, 0),
		"ほかの resource の操作が知らない値": trailPlanned("aws_x.this", "unknown") + none,
		"読めない行が在る":               "broken\n" + none,
		"addr が数の変更が在る":          `{"@level":"info","type":"planned_change","change":{"resource":{"addr":1},"action":"create"}}` + "\n" + trailSummary(0, 1, 0, 0),
		"address の無い変更が在る":       `{"@level":"info","type":"planned_change","change":{"action":"create"}}` + "\n" + trailSummary(0, 1, 0, 0),
		"trail が別の address へ移る": `{"@level":"info","type":"planned_change","change":{"resource":{"addr":"aws_cloudtrail.x"},"previous_resource":{"addr":"` +
			trailAddr + `"},"action":"move"}}` + "\n" + none,
		"trail が別の address で作り直される": `{"@level":"info","type":"planned_change","change":{"resource":{"addr":"aws_cloudtrail.x"},"previous_resource":{"addr":"` +
			trailAddr + `"},"action":"replace"}}` + "\n" + trailSummary(0, 1, 0, 1),
		"change が object でない": `{"@level":"info","type":"planned_change","change":42}` + "\n" + none,
	}
	// 件数は操作に合わせ、trail の操作だけが理由で落ちる入力にする。
	for action, summary := range map[string]string{
		"create": trailSummary(0, 1, 0, 0), "delete": trailSummary(0, 0, 0, 1), "replace": trailSummary(0, 1, 0, 1),
		"remove": none, "import": none, "move": none, "unknown": none, "": none,
	} {
		bad["trail の操作が「"+action+"」"] = trailPlanned(trailAddr, action) + summary
	}
	for name, plan := range bad {
		t.Run(name+"なら errTrailPlan", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, trailPlanKeeps([]byte(plan), trailAddr), errTrailPlan)
		})
	}
}
