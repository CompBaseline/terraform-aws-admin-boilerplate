package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/auditstage"
	"scripts/lib/pendingenvs"
)

// stagedTree は、立ち上げの途中の木。closed は終わった env、pending は root の在る途中の env で、残りのメンバーは root が無い。
type stagedTree struct {
	closed, pending   []string
	guardduty, reader bool
	sources           []string
}

var (
	vaultTree  = stagedTree{pending: []string{"log-archive"}}
	configTree = stagedTree{closed: []string{"log-archive"}, guardduty: true}
	trailTree  = stagedTree{closed: []string{"log-archive"}, pending: []string{"security"}, guardduty: true}
	readerTree = stagedTree{closed: []string{"log-archive", "security"}, pending: []string{"dev"}, guardduty: true, reader: true}
)

var allSources = []string{"admin", "security", "log-archive", "dev", "stg", "prd"}

func stagedIDs() map[string]string {
	return map[string]string{
		"log-archive": auditLA, "security": auditSecurity,
		"dev": strings.Repeat("4", 12), "stg": strings.Repeat("6", 12), "prd": strings.Repeat("7", 12),
	}
}

func (s stagedTree) files(t *testing.T) map[string]string {
	t.Helper()

	sources := s.sources
	if sources == nil {
		sources = allSources
	}

	list, err := json.Marshal(sources)
	require.NoError(t, err)

	root, landing := auditRootTF, auditLandingPolicyTF
	if s.guardduty {
		root, landing = auditGDRootTF, auditGDLandingPolicyTF
	}

	root = strings.Replace(root, `["admin"]`, string(list), 1)
	if s.reader {
		root = strings.Replace(root, "retention_days = 365\n", "retention_days = 365\naudit_reader_account_id = local.account_ids[\"security\"]\n", 1)
	}

	files := auditFilesWith(root, auditReaderPolicyTF, landing)

	var pending []string

	for _, env := range pendingenvs.Members() {
		if !slices.Contains(s.closed, env) {
			pending = append(pending, env)
		}
	}

	decl, err := json.Marshal(map[string]any{"root_decl": map[string]any{"pending_envs": pending}})
	require.NoError(t, err)

	files[auditStageDeclAt] = string(decl)

	for _, env := range append(append([]string{}, s.closed...), s.pending...) {
		for _, dir := range []string{"env/" + env, "env/" + env + "/identity"} {
			files[path.Join(testUsecase, repoFromAuditRoot, dir, "main.tf")] = ""
		}
	}

	return files
}

func filesOptions(files map[string]string) options {
	o := testOptions()
	o.usecase = testUsecase
	o.readFile, o.readDir = readFiles(files), readDirs(files)

	return o
}

func (s stagedTree) options(t *testing.T) options {
	t.Helper()

	return filesOptions(s.files(t))
}

func (s stagedTree) progress(t *testing.T) auditProgress {
	t.Helper()

	_, p, err := readAuditProgress(s.options(t))
	require.NoError(t, err)

	return p
}

func completeProgress(t *testing.T) auditProgress {
	t.Helper()

	_, p, err := readAuditProgress(auditOptions(auditRootTF))
	require.NoError(t, err)

	return p
}

// watchingAlarm は、配信の途絶を見る構成の alarm。
func watchingAlarm(state string) map[string]any {
	topic := []string{auditTopicARN}
	a := alarmBody(state, true, topic, topic, topic)

	for k, v := range map[string]any{
		"Namespace": "AWS/S3", "MetricName": "PutRequests", "Statistic": "Sum", "Period": 3600, "EvaluationPeriods": 1, "Threshold": 1.0,
		"ComparisonOperator": "LessThanThreshold", "TreatMissingData": "breaching",
		"Dimensions": []map[string]string{{"Name": "FilterId", "Value": "delivery"}, {"Name": "BucketName", "Value": auditBucket}},
	} {
		a[k] = v
	}

	return a
}

func alarmsOf(t *testing.T, bodies ...map[string]any) awsResult {
	t.Helper()

	return ok(auditJSON(t, map[string]any{"MetricAlarms": bodies}))
}

func Test_readAuditProgress(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		tree stagedTree
		want auditstage.Stage
	}{
		"保管庫だけ": {vaultTree, auditstage.Vault}, "Config まで": {configTree, auditstage.Config},
		"trail まで": {trailTree, auditstage.Trail}, "読み手まで": {readerTree, auditstage.Reader},
	} {
		t.Run(name+"の木の段を返す", func(t *testing.T) {
			t.Parallel()

			d, p, err := readAuditProgress(c.tree.options(t))
			require.NoError(t, err)
			assert.Equal(t, c.want, p.stage)
			assert.Equal(t, allSources, d.configSources)
			assert.Equal(t, c.tree.reader, d.reader)
		})
	}

	t.Run("完成の木は、root を探さず、配信元の宣言が0件でも段で落とさない", func(t *testing.T) {
		t.Parallel()

		o := auditOptions(strings.Replace(auditRootTF, `["admin"]`, `[]`, 1))
		require.Nil(t, o.readDir)

		_, p, err := readAuditProgress(o)
		require.NoError(t, err)
		assert.Equal(t, auditstage.Complete, p.stage)
	})

	for name, sources := range map[string][]string{
		"1つ落ちた":         {"admin", "security", "log-archive", "dev", "stg"},
		"管理アカウントが落ちた":   {"security", "log-archive", "dev", "stg", "prd"},
		"知らない env を足した": append([]string{"other"}, allSources...),
		"空にした":          {},
	} {
		t.Run("途中の木で、配信元の宣言を"+name+"なら ErrStage", func(t *testing.T) {
			t.Parallel()

			tree := configTree
			tree.sources = sources
			_, _, err := readAuditProgress(tree.options(t))
			require.ErrorIs(t, err, auditstage.ErrStage)
			assert.ErrorContains(t, err, "config_source_envs")
		})
	}

	t.Run("どの段にも当たらない組は ErrStage", func(t *testing.T) {
		t.Parallel()

		tree := vaultTree
		tree.guardduty = true
		_, _, err := readAuditProgress(tree.options(t))
		require.ErrorIs(t, err, auditstage.ErrStage)
	})

	t.Run("段の宣言が無ければ ErrStage で、監査の宣言の失敗とは分ける", func(t *testing.T) {
		t.Parallel()

		files := configTree.files(t)
		delete(files, auditStageDeclAt)
		_, _, err := readAuditProgress(filesOptions(files))
		require.ErrorIs(t, err, auditstage.ErrStage)

		files = configTree.files(t)
		files[path.Join(testUsecase, auditRootFile)] = "module {"
		_, _, err = readAuditProgress(filesOptions(files))
		require.ErrorIs(t, err, errHCL)
		require.NotErrorIs(t, err, auditstage.ErrStage)
	})

	t.Run("段は、作業ディレクトリでなく -usecase の在る木の宣言から読む", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		usecase := filepath.Join(dir, "env", "log-archive")

		for name, src := range configTree.files(t) {
			rel, err := filepath.Rel(testUsecase, name)
			require.NoError(t, err)

			file := filepath.Join(usecase, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))

			// root の存在を示す空ファイルで、-usecase 直下の main.tf の宣言を上書きしない。
			if src != "" || file != filepath.Join(usecase, auditRootFile) {
				require.NoError(t, os.WriteFile(file, []byte(src), 0o600))
			}
		}

		cwd, err := os.Getwd()
		require.NoError(t, err)

		relative, err := filepath.Rel(cwd, usecase)
		require.NoError(t, err)

		o := testOptions()
		o.usecase, o.readFile, o.readDir = relative, os.ReadFile, os.ReadDir
		_, p, err := readAuditProgress(o)
		require.NoError(t, err)
		assert.Equal(t, auditstage.Config, p.stage)
	})

	t.Run("log-archive の root がまだ無い木は、監査の宣言を探さずに ErrStage", func(t *testing.T) {
		t.Parallel()

		_, _, err := readAuditProgress(filesOptions(unplacedFiles(t)))
		require.ErrorIs(t, err, auditstage.ErrStage)
		assert.ErrorContains(t, err, "log-archive の root がまだありません")
	})

	t.Run("配信元の宣言の知らない名前は、値を出さずに件数だけ出す", func(t *testing.T) {
		t.Parallel()

		tree := configTree
		tree.sources = append([]string{auditOrgID}, allSources[1:]...)
		_, _, err := readAuditProgress(tree.options(t))
		require.ErrorContains(t, err, "（無い env（admin）、知らない名前 1 件）")
		assert.NotContains(t, err.Error(), auditOrgID)
	})
}

// unplacedFiles は、メンバーの env の root が1つも無い木。
func unplacedFiles(t *testing.T) map[string]string {
	t.Helper()

	files := stagedTree{}.files(t)
	delete(files, path.Join(testUsecase, auditRootFile))

	return files
}

func Test_auditProgress_announce(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	r := newReport(&out, "T")
	completeProgress(t).announce(r)
	assert.Equal(t, "# T\n", out.String(), "完成の木では何も足さない")

	configTree.progress(t).announce(r)
	assert.Equal(t, "# T\n  立ち上げの途中の木です: 管理アカウントの Config を足した段\n", out.String())
}

func Test_auditProgress_skipGuardDuty(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	r := newReport(&out, "T")
	completeProgress(t).skipGuardDuty(r)
	assert.Equal(t, "# T\n  GuardDuty の受けの Bucket は確かめていません（宣言の書き手に guardduty が無い）\n", out.String())
	assert.Empty(t, r.open)

	vaultTree.progress(t).skipGuardDuty(r)
	assert.Equal(t, []string{"GuardDuty の受けの Bucket（書き手をまだ渡していない）"}, r.open)
}

func Test_checkVaultAlarm(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, stage auditstage.Stage, state string) (string, error) {
		t.Helper()

		var out bytes.Buffer

		r := newReport(&out, "T")
		f := newFakeAWS(t, map[string]awsResult{describeAlarms: alarmsOf(t, watchingAlarm(state))})
		require.NoError(t, checkVaultAlarm(testClient(f), r, auditTestNames(), stage))

		return out.String(), r.result()
	}

	for _, stage := range []auditstage.Stage{auditstage.Complete, auditstage.Vault} {
		t.Run(string(stage)+"では、状態が ALARM であることを求める", func(t *testing.T) {
			t.Parallel()

			_, err := run(t, stage, "ALARM")
			require.NoError(t, err)

			out, err := run(t, stage, "OK")
			require.ErrorIs(t, err, errNG)
			assert.Contains(t, out, "❌ alarm の状態が ALARM（書き手の配信の前）")
			assert.NotContains(t, out, "確かめていません")
		})
	}

	for _, stage := range []auditstage.Stage{auditstage.Config, auditstage.Trail, auditstage.Reader} {
		for _, state := range []string{"OK", "ALARM", "INSUFFICIENT_DATA"} {
			t.Run(string(stage)+"では、状態が "+state+" でも通し、状態を確かめていないと出す", func(t *testing.T) {
				t.Parallel()

				out, err := run(t, stage, state)
				require.NoError(t, err)
				assert.Contains(t, out, "\n  確かめていません: 配信の途絶の alarm の状態（発報は確かめていない）\n")
				assert.NotContains(t, out, "✅ alarm の状態")
			})
		}
	}
}

func Test_checkAuditAlarmShape(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, resp awsResult) (string, error, error) {
		t.Helper()

		var out bytes.Buffer

		r := newReport(&out, "T")
		err := checkAuditAlarmShape(testClient(newFakeAWS(t, map[string]awsResult{describeAlarms: resp})), r, auditTestNames())

		return out.String(), err, r.result()
	}

	edited := func(key string, value any) map[string]any {
		a := watchingAlarm("OK")
		a[key] = value

		return a
	}

	for name, c := range map[string]struct {
		bodies []map[string]any
		line   string
	}{
		"0件":             {[]map[string]any{}, "❌ 配信の途絶の alarm がただ1つ在る（0 件）"},
		"2件":             {[]map[string]any{watchingAlarm("OK"), watchingAlarm("OK")}, "❌ 配信の途絶の alarm がただ1つ在る（2 件）"},
		"action が無効":     {[]map[string]any{edited("ActionsEnabled", false)}, "❌ " + alarmNotifiesLine},
		"通知先が Topic でない": {[]map[string]any{edited("AlarmActions", []string{"x"})}, "❌ " + alarmNotifiesLine},
		"途絶を見ない構成":       {[]map[string]any{edited("TreatMissingData", "notBreaching")}, "❌ alarm が、保管庫への1時間の書き込みが0件か欠けていることを見る構成"},
	} {
		t.Run(name+"なら NG", func(t *testing.T) {
			t.Parallel()

			out, err, res := run(t, alarmsOf(t, c.bodies...))
			require.NoError(t, err)
			require.ErrorIs(t, res, errNG)
			assert.Contains(t, out, c.line)
		})
	}

	t.Run("aws の失敗は NG にせず errAWSFailed", func(t *testing.T) {
		t.Parallel()

		_, err, _ := run(t, fail(t, "An error occurred (AccessDenied)"))
		require.ErrorIs(t, err, errAWSFailed)
	})
}

func Test_metricAlarm_watchesDelivery(t *testing.T) {
	t.Parallel()

	decode := func(t *testing.T, body map[string]any) metricAlarm {
		t.Helper()

		var a metricAlarm
		require.NoError(t, json.Unmarshal([]byte(auditJSON(t, body)), &a))

		return a
	}

	dimensions := func(pairs ...string) []map[string]string {
		var ds []map[string]string
		for i := 0; i < len(pairs); i += 2 {
			ds = append(ds, map[string]string{"Name": pairs[i], "Value": pairs[i+1]})
		}

		return ds
	}

	assert.True(t, decode(t, watchingAlarm("OK")).watchesDelivery(auditBucket))

	for name, c := range map[string]struct {
		key   string
		value any
	}{
		"namespace":            {"Namespace", "AWS/Lambda"},
		"metric":               {"MetricName", "GetRequests"},
		"統計":                   {"Statistic", "Average"},
		"単位":                   {"Unit", "Bytes"},
		"ほかの Bucket":           {"Dimensions", dimensions("BucketName", "other", "FilterId", "delivery")},
		"ほかの filter":           {"Dimensions", dimensions("BucketName", auditBucket, "FilterId", "other")},
		"filter の無い dimension": {"Dimensions", dimensions("BucketName", auditBucket)},
		"余分な dimension":        {"Dimensions", dimensions("BucketName", auditBucket, "FilterId", "delivery", "X", "y")},
		"間隔":                   {"Period", 300},
		"回数":                   {"EvaluationPeriods", 2},
		"閾値":                   {"Threshold", 0},
		"閾値が無い":                {"Threshold", nil},
		"比べ方":                  {"ComparisonOperator", "GreaterThanThreshold"},
		"欠落の扱い":                {"TreatMissingData", "missing"},
	} {
		t.Run(name+"が違えば false", func(t *testing.T) {
			t.Parallel()

			body := watchingAlarm("OK")
			body[c.key] = c.value
			assert.False(t, decode(t, body).watchesDelivery(auditBucket))
		})
	}
}

func Test_checkTrailDelivery(t *testing.T) {
	t.Parallel()

	prefix := auditTrailPrefix(auditOrgID)

	t.Run("trail の無い段では、AWS を読まずに確かめていないと出す", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		f := newFakeAWS(t, nil)
		require.NoError(t, checkTrailDelivery(testClient(f), newReport(&out, "T"), auditTestNames(), auditstage.Config, prefix, 365))
		assert.Equal(t, "# T\n  確かめていません: 組織の trail の配信と保持（trail がまだ無い）\n", out.String())
		assert.Empty(t, f.joined())
	})

	for _, stage := range []auditstage.Stage{auditstage.Trail, auditstage.Reader, auditstage.Complete} {
		t.Run(string(stage)+"では、配信が無ければ NG", func(t *testing.T) {
			t.Parallel()

			r := newReport(&bytes.Buffer{}, "T")
			f := newFakeAWS(t, map[string]awsResult{listTrailObj: ok(noObjects)})
			require.NoError(t, checkTrailDelivery(testClient(f), r, auditTestNames(), stage, prefix, 365))
			require.ErrorIs(t, r.result(), errNG)
		})
	}
}

func Test_checkWriterAlarm(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, stage auditstage.Stage, state string) (string, error) {
		t.Helper()

		var out bytes.Buffer

		r := newReport(&out, "T")
		f := newFakeAWS(t, map[string]awsResult{describeAlarms: alarmsOf(t, watchingAlarm(state))})
		require.NoError(t, checkWriterAlarm(testClient(f), r, auditTestNames(), stage))

		return out.String(), r.result()
	}

	t.Run("trail の無い段では、ALARM でも通し、状態を確かめていないと出す", func(t *testing.T) {
		t.Parallel()

		out, err := run(t, auditstage.Config, "ALARM")
		require.NoError(t, err)
		assert.Contains(t, out, "  確かめていません: 配信の途絶の alarm の状態")
	})

	for _, stage := range []auditstage.Stage{auditstage.Trail, auditstage.Reader, auditstage.Complete} {
		t.Run(string(stage)+"では、状態が OK であることを求める", func(t *testing.T) {
			t.Parallel()

			_, err := run(t, stage, "OK")
			require.NoError(t, err)

			out, err := run(t, stage, "ALARM")
			require.ErrorIs(t, err, errNG)
			assert.Contains(t, out, "❌ alarm の状態が OK（書き手の配信の後）")
		})
	}
}

func (s stagedTree) vaultResponses(t *testing.T) map[string]awsResult {
	t.Helper()

	r := vaultResponses(t)
	if s.guardduty {
		r = gdVaultResponses(t)
	}

	land, vault := landingSids(), auditSids()
	for _, id := range stagedIDs() {
		land["AWSConfigBucketDelivery"+id] = "Allow"
	}

	if s.reader {
		vault["ReaderList"], vault["ReaderGet"] = "Allow", "Allow"
	}

	r[getLandingPolicy], r[getPolicy] = policyWith(t, land), policyWith(t, vault)
	r[describeAlarms] = alarmsOf(t, watchingAlarm("ALARM"))

	return r
}

func runCheckAuditVaultStageCases(t *testing.T) {
	t.Helper()

	t.Run("完成の木の出力と AWS の呼び出しの並び", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		f := newFakeAWS(t, vaultResponses(t))
		require.NoError(t, checkAuditVault(auditOptions(auditRootTF), testClient(f), &out))
		assert.Equal(t, []string{callerIdentity, getObjectLock, getPolicy, describeAlarms, describeDeliv, getLandingLock, getLandingPolicy, getReplication, describeReplAlarms}, f.joined())

		notifies := "の alarm の action が有効で、ALARM・OK・INSUFFICIENT_DATA の通知先がどれも ops-notification の Topic だけ\n"
		assert.Equal(t, "# log-archive の証跡の保管庫（書き手の前の確認）\n"+
			"✅ Object Lock が有効で、既定の保持が在る\n✅ 既定の保持の mode が COMPLIANCE\n✅ 既定の保持が 365 日（env の root の retention_days）\n"+
			"✅ 保管庫の Bucket Policy の文の Sid が空でなく重ならない\n✅ 保管庫の Bucket Policy に宣言の文が、宣言の Effect でそろう（Sid と Effect）\n✅ 保管庫の Bucket Policy に宣言に無い文が無い\n"+
			"✅ 配信の途絶の alarm がただ1つ在る（1 件）\n✅ alarm の状態が ALARM（書き手の配信の前）\n✅ alarm の action が有効で、ALARM・OK・INSUFFICIENT_DATA の通知先がどれも ops-notification の Topic だけ\n"+
			"✅ Bucket の delivery source の delivery がただ1つ在る（1 件）\n✅ delivery の送り先がアクセスログの Log Group の delivery destination\n"+
			"✅ 受けの Bucket の Object Lock が有効でない\n"+
			"✅ 受けの Bucket の Bucket Policy の文の Sid が空でなく重ならない\n✅ 受けの Bucket の Bucket Policy に宣言の文が、宣言の Effect でそろう（Sid と Effect）\n"+
			"✅ 受けの Bucket の Bucket Policy の Config の配信元ごとの文が、宣言の配信元の数だけ在る（1 件、宣言 1）\n✅ 受けの Bucket の Bucket Policy に宣言に無い文が無い\n"+
			"✅ 受けの Bucket の複製のルールがただ1つの config-to-vault（1 件）\n✅ 複製のルールが Enabled で、送り先が保管庫\n"+
			"✅ 複製の失敗の alarm がただ1つ在る（1 件）\n✅ 複製の失敗"+notifies+"✅ 複製の滞りの alarm がただ1つ在る（1 件）\n✅ 複製の滞り"+notifies+
			"  GuardDuty の受けの Bucket は確かめていません（宣言の書き手に guardduty が無い）\n", out.String())
	})

	t.Run("保管庫だけの段は、完成の木と同じく状態が ALARM であることを求める", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		r := vaultTree.vaultResponses(t)
		require.NoError(t, checkAuditVault(vaultTree.options(t), testClient(newFakeAWS(t, r)), &out))
		assert.Contains(t, out.String(), "✅ alarm の状態が ALARM（書き手の配信の前）")
		assert.True(t, strings.HasSuffix(out.String(), "\n⚠️ 途中の段の確認です。確かめていないものが 1 件在ります: GuardDuty の受けの Bucket（書き手をまだ渡していない）\n"))

		r[describeAlarms] = alarmsOf(t, watchingAlarm("OK"))
		require.ErrorIs(t, checkAuditVault(vaultTree.options(t), testClient(newFakeAWS(t, r)), &bytes.Buffer{}), errNG)
	})

	for name, tree := range map[string]stagedTree{"Config まで": configTree, "trail まで": trailTree, "読み手まで": readerTree} {
		t.Run(name+"の段は、状態を見ずに通し、終わりの行で確かめていないと言う", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, checkAuditVault(tree.options(t), testClient(newFakeAWS(t, tree.vaultResponses(t))), &out))
			assert.True(t, strings.HasSuffix(out.String(), "\n⚠️ 途中の段の確認です。確かめていないものが 1 件在ります: 配信の途絶の alarm の状態（発報は確かめていない）\n"))
			assert.Contains(t, out.String(), "が、宣言の配信元の数だけ在る（6 件、宣言 6）")
		})
	}

	for _, entry := range []string{"audit-vault-check", "audit-writer-check"} {
		broken := configTree.files(t)
		broken[path.Join(testUsecase, auditRootFile)] = "module {"

		for name, c := range map[string]struct {
			files map[string]string
			code  int
		}{
			"log-archive の root がまだ無い木": {unplacedFiles(t), 1},
			"監査の宣言を読めない木":               {broken, 2},
		} {
			t.Run(entry+" は、"+name+"なら、AWS を読まずに "+strconv.Itoa(c.code)+" で終わる", func(t *testing.T) {
				t.Parallel()

				f := newFakeAWS(t, nil)
				d := testDeps(f, "", nil)
				d.readFile, d.readDir = readFiles(c.files), readDirs(c.files)
				code := execute([]string{entry, "-project", testProject, "-region", testRegion, "-usecase", testUsecase}, &bytes.Buffer{}, d)
				assert.Equal(t, c.code, code)
				assert.Empty(t, f.joined())
			})
		}
	}

	t.Run("段を決められなければ、AWS を読まない", func(t *testing.T) {
		t.Parallel()

		tree := vaultTree
		tree.guardduty = true
		f := newFakeAWS(t, nil)
		err := checkAuditVault(tree.options(t), testClient(f), &bytes.Buffer{})
		require.ErrorIs(t, err, auditstage.ErrStage)
		assert.Empty(t, f.joined())
	})
}

func configCalls(id string) [3]string {
	base := "AWSLogs/" + id + "/Config/"

	return [3]string{listSegments(base), listObjects(base + testRegion + "/"), "s3api get-object-retention --bucket " + auditBucket + " --key " + configKeyOf(id)}
}

func configKeyOf(id string) string {
	return "AWSLogs/" + id + "/Config/" + testRegion + "/2026/12/4/ConfigSnapshot/y.json.gz"
}

// stagedWriterResponses は、Bucket Policy に全配信元を載せ、Config の配信応答は envs 分だけ用意する。
func stagedWriterResponses(t *testing.T, state string, envs ...string) map[string]awsResult {
	t.Helper()

	r := writerResponses(t)
	delete(r, listConfigRegions)
	delete(r, listConfigObjects)
	delete(r, getReplicaRet)

	ids := stagedIDs()
	r[accountIDsParam] = accountIDsOf(t, auditJSON(t, ids))
	ids["admin"] = auditAdmin

	var deliveries []map[string]any
	for _, env := range allSources {
		deliveries = append(deliveries, deliveryOf(ids[env]))
	}

	r[getLandingPolicy] = landingPolicyOf(t, deliveries...)
	r[describeAlarms] = alarmsOf(t, watchingAlarm(state))

	for _, env := range envs {
		calls := configCalls(ids[env])
		r[calls[0]] = regionsOf("AWSLogs/"+ids[env]+"/Config/", testRegion)
		r[calls[1]] = objectsOf(configKeyOf(ids[env]), replicaCreated)
		r[calls[2]] = retentionOf("COMPLIANCE", replicaRetainEnd)
	}

	return r
}

func runCheckAuditWriterStageCases(t *testing.T) {
	t.Helper()

	run := func(t *testing.T, tree stagedTree, responses map[string]awsResult) (string, *fakeAWS, error) {
		t.Helper()

		var out bytes.Buffer

		f := newFakeAWS(t, responses)
		err := checkAuditWriter(tree.options(t), testClient(f), &out)

		return out.String(), f, err
	}

	t.Run("完成の木の出力と AWS の呼び出しの並び", func(t *testing.T) {
		t.Parallel()

		out, f, err := runWriter(t, writerResponses(t))
		require.NoError(t, err)
		assert.Equal(t, []string{
			callerIdentity, describeOrg, listTrailObj, getRetention, accountIDsParam, getLandingPolicy,
			listConfigRegions, listConfigObjects, getReplicaRet, describeReplAlarms, describeAlarms,
		}, f.joined())
		assert.Equal(t, "# log-archive の証跡の保管庫（書き手の後の確認）\n"+
			"✅ 組織の trail が配信した object が在る（AWSLogs/<組織の ID>/ の下）\n✅ object に保持が付く\n✅ object の保持の mode が COMPLIANCE\n✅ object の保持の期限が、作成から 365 日（env の root の retention_days）\n"+
			"✅ 宣言の配信元と、受けの Bucket の Bucket Policy の配信の文の配信元（Sid・Resource・aws:SourceAccount）が一致する（宣言 1、Bucket Policy 1）\n"+
			"✅ Config（admin）が受けの Bucket に配信した object が在る（いつの配信かは見ていない）\n✅ Config（admin）: 保管庫の同じ key に replica が在る\n✅ Config（admin）: replica に保持が付く\n"+
			"✅ Config（admin）: replica の保持の mode が COMPLIANCE\n✅ Config（admin）: replica の保持の期限が、受けの Bucket での作成から 365 日以上（env の root の retention_days）\n"+
			"  Config（admin）: replica の保持の起点は、受けの Bucket での作成から 5m0s\n"+
			"✅ 複製の失敗の alarm がただ1つ在る（1 件）\n✅ 複製の失敗の alarm の状態が ALARM でない（OK か INSUFFICIENT_DATA）\n"+
			"✅ 複製の滞りの alarm がただ1つ在る（1 件）\n✅ 複製の滞りの alarm の状態が ALARM でない（OK か INSUFFICIENT_DATA）\n"+
			"✅ 配信の途絶の alarm がただ1つ在る（1 件）\n✅ alarm の状態が OK（書き手の配信の後）\n✅ alarm の action が有効で、ALARM・OK・INSUFFICIENT_DATA の通知先がどれも ops-notification の Topic だけ\n", out)
	})

	t.Run("保管庫だけの段は、AWS を読まずに errNoWriterYet", func(t *testing.T) {
		t.Parallel()

		out, f, err := run(t, vaultTree, nil)
		require.ErrorIs(t, err, errNoWriterYet)
		assert.Empty(t, f.joined())
		assert.Empty(t, out)
	})

	t.Run("Config までの段は、管理アカウントと log-archive の配信だけを見て、残りを終わりの行で挙げる", func(t *testing.T) {
		t.Parallel()

		out, f, err := run(t, configTree, stagedWriterResponses(t, "ALARM", "admin", "log-archive"))
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(out, "# Config の確認（log-archive・admin）\n  立ち上げの途中の木です: 管理アカウントの Config を足した段\n"))
		assert.True(t, strings.HasSuffix(out, "\n⚠️ 途中の段の確認です。確かめていないものが 3 件在ります: 組織の trail の配信と保持（trail がまだ無い）、"+
			"Config の配信（root がまだ無い env（security・dev・stg・prd））、配信の途絶の alarm の状態（発報は確かめていない）\n"))
		assert.Contains(t, out, "（宣言 6、Bucket Policy 6）")
		assert.Equal(t, 5, strings.Count(out, "✅ Config（admin）"))
		assert.Equal(t, 5, strings.Count(out, "✅ Config（log-archive）"))
		assert.NotContains(t, f.joined(), listTrailObj)
		assert.NotContains(t, f.joined(), getRetention)
		assertNoAuditIdentifiers(t, out)
	})

	for name, c := range map[string]struct {
		call int
		resp func(t *testing.T) awsResult
	}{
		"未配信":         {1, func(*testing.T) awsResult { return ok(noObjects) }},
		"replica が無い": {2, func(t *testing.T) awsResult { return fail(t, noSuchKey) }},
		"保持が無い":       {2, func(t *testing.T) awsResult { return fail(t, noObjectLock) }},
		"mode が違う":    {2, func(*testing.T) awsResult { return retentionOf("GOVERNANCE", replicaRetainEnd) }},
		"期限が短い":       {2, func(*testing.T) awsResult { return retentionOf("COMPLIANCE", "2027-01-04T01:05:00+00:00") }},
	} {
		for env, id := range map[string]string{"admin": auditAdmin, "log-archive": auditLA} {
			t.Run("Config までの段で、"+env+" の Config が"+name+"なら NG", func(t *testing.T) {
				t.Parallel()

				r := stagedWriterResponses(t, "OK", "admin", "log-archive")
				r[configCalls(id)[c.call]] = c.resp(t)
				out, _, err := run(t, configTree, r)
				require.ErrorIs(t, err, errNG)
				assert.Contains(t, out, "❌ Config（"+env+"）")
				assert.Equal(t, 1, strings.Count(out, "❌"))
			})
		}
	}

	t.Run("宣言と Bucket Policy から同じ env が落ちた木は、AWS を読まずに ErrStage", func(t *testing.T) {
		t.Parallel()

		tree := configTree
		tree.sources = allSources[:5]
		_, f, err := run(t, tree, nil)
		require.ErrorIs(t, err, auditstage.ErrStage)
		assert.Empty(t, f.joined())
	})

	t.Run("trail までの段は、security の配信も待ち、trail と alarm を完成の木と同じに見る", func(t *testing.T) {
		t.Parallel()

		good := stagedWriterResponses(t, "OK", "admin", "log-archive", "security")
		out, _, err := run(t, trailTree, good)
		require.NoError(t, err)
		assert.Contains(t, out, "✅ 組織の trail が配信した object が在る")
		assert.Contains(t, out, "✅ alarm の状態が OK（書き手の配信の後）")
		assert.True(t, strings.HasSuffix(out, "\n⚠️ 途中の段の確認です。確かめていないものが 1 件在ります: Config の配信（root がまだ無い env（dev・stg・prd））\n"))

		for key, resp := range map[string]awsResult{
			listTrailObj:                  ok(noObjects),
			configCalls(auditSecurity)[1]: ok(noObjects),
			describeAlarms:                alarmsOf(t, watchingAlarm("ALARM")),
		} {
			_, _, err := run(t, trailTree, with(good, key, resp))
			require.ErrorIs(t, err, errNG, key)
		}
	})

	t.Run("読み手までの段は、置いた dev の配信を、立ち上げの途中でも終わった後でも待つ", func(t *testing.T) {
		t.Parallel()

		closed := readerTree
		closed.closed, closed.pending = []string{"log-archive", "security", "dev"}, nil

		for _, tree := range []stagedTree{readerTree, closed} {
			good := stagedWriterResponses(t, "OK", "admin", "log-archive", "security", "dev")
			out, _, err := run(t, tree, good)
			require.NoError(t, err)
			assert.Contains(t, out, "Config の配信（root がまだ無い env（stg・prd））")

			_, _, err = run(t, tree, with(good, configCalls(stagedIDs()["dev"])[1], ok(noObjects)))
			require.ErrorIs(t, err, errNG)
		}
	})

	t.Run("読み手までの段も、trail・alarm・security の Config を落とす", func(t *testing.T) {
		t.Parallel()

		good := stagedWriterResponses(t, "OK", "admin", "log-archive", "security", "dev")

		for key, c := range map[string]struct {
			resp awsResult
			line string
		}{
			listTrailObj:                  {ok(noObjects), "❌ 組織の trail が配信した object が在る"},
			configCalls(auditSecurity)[1]: {ok(noObjects), "❌ Config（security）"},
			describeAlarms:                {alarmsOf(t, watchingAlarm("ALARM")), "❌ alarm の状態が OK（書き手の配信の後）"},
		} {
			out, _, err := run(t, readerTree, with(good, key, c.resp))
			require.ErrorIs(t, err, errNG, key)
			assert.Contains(t, out, c.line)
		}
	})

	t.Run("最後の env を置いた段は、6つとも待ち、確かめていないものが無い", func(t *testing.T) {
		t.Parallel()

		last := readerTree
		last.closed, last.pending = []string{"log-archive", "security", "dev", "stg"}, []string{"prd"}
		out, _, err := run(t, last, stagedWriterResponses(t, "OK", allSources...))
		require.NoError(t, err)
		assert.NotContains(t, out, "確かめていない")

		for _, env := range []string{"stg", "prd"} {
			out, _, err := run(t, last, with(stagedWriterResponses(t, "OK", allSources...), configCalls(stagedIDs()[env])[1], ok(noObjects)))
			require.ErrorIs(t, err, errNG)
			assert.Contains(t, out, "❌ Config（"+env+"）")
		}
	})
}
