package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/testenv"
	"scripts/lib/xerrors"
)

const (
	otherDoc = "docs/setup/notification-response.xx.md"
	envMain  = `module "a" {
	source = "../../usecases/a"
}
`
	mainTF = `locals {
	kinds = {
		failed = { metric = "x" }
		"sent" = { metric = "y" }
	}
}

resource "aws_cloudwatch_log_metric_filter" "f" {
	for_each = local.kinds
}

resource "aws_cloudwatch_metric_alarm" "many" {
	for_each      = aws_cloudwatch_log_metric_filter.f
	alarm_actions = [var.notify_topic_arn]
}

resource "aws_budgets_budget" "b" {
	notification {
		notification_type         = "ACTUAL"
		threshold                 = 85
		subscriber_sns_topic_arns = [var.notification_topic_arn]
	}
	notification {
		notification_type         = "FORECASTED"
		threshold                 = 100
		subscriber_sns_topic_arns = [var.notification_topic_arn]
	}
}

resource "aws_scheduler_schedule" "s" {
	target {
		arn = var.topic_arn
	}
}

resource "aws_chatbot_slack_channel_configuration" "c" {
	sns_topic_arns = [var.topic_arn]
}

resource "aws_sqs_queue" "q" {
	name = "q"
	lifecycle {
		precondition {
			condition     = var.notify_topic_arn != ""
			error_message = "x"
		}
	}
}
`
)

var validIDs = []string{
	"a/m/aws_budgets_budget.b[ACTUAL-85]",
	"a/m/aws_budgets_budget.b[FORECASTED-100]",
	"a/m/aws_cloudwatch_metric_alarm.many[failed]",
	"a/m/aws_cloudwatch_metric_alarm.many[sent]",
	"a/m/aws_scheduler_schedule.s",
}

func doc(ids ...string) string {
	var b strings.Builder
	b.WriteString("# 手順書\n\n## 1. 役\n\n| 役 | 担当 |\n| --- | --- |\n| 見る人 | 読む |\n\n## 2. 通知\n\n| 急ぎ | 意味 |\n| --- | --- |\n| すぐ | 読む |\n\n| 通知 | 手順 |\n| --- | --- |\n")
	for _, id := range ids {
		b.WriteString("| 名前 | 3.1 <!-- notification: " + id + " --> |\n")
	}

	return b.String()
}

// tree は、対応の取れた木に files を重ねて書き、その場所を返す。中身が空のファイルは置かない。
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	all := map[string]string{
		"env/dev/main.tf":                envMain,
		"usecases/a/main.tf":             "module \"m\" {\n  source = \"./internal/m\"\n}\n",
		"usecases/a/internal/m/main.tf":  mainTF,
		"usecases/a/tests/setup/main.tf": "resource \"aws_unknown\" \"x\" {\n  t = var.topic_arn\n}\n",
		docFile:                          doc(validIDs...),
	}
	for k, v := range files {
		all[k] = v
	}
	base := t.TempDir()
	for rel, content := range all {
		if content == "" {
			continue
		}
		p := filepath.Join(base, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}

	return base
}

func Test_run(t *testing.T) {
	t.Parallel()

	const module = "usecases/a/internal/m/main.tf"
	alarm := func(body string) string {
		return mainTF + "\nresource \"aws_cloudwatch_metric_alarm\" \"new\" {\n" + body + "\n}\n"
	}

	t.Run("通知と表が対応していれば通り、数を出す", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		require.NoError(t, run(nil, tree(t, nil), &out))
		assert.Contains(t, out.String(), "1 件の通知 5 種類が、手順書 1 件")
	})

	t.Run("訳が在れば、訳も数える", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		require.NoError(t, run(nil, tree(t, map[string]string{otherDoc: doc(validIDs...)}), &out))
		assert.Contains(t, out.String(), "手順書 2 件")
	})

	violations := map[string]struct {
		files map[string]string
		want  string
	}{
		"通知を足して行を足さない": {
			map[string]string{module: alarm("  alarm_actions = [var.notify_topic_arn]")},
			docFile + ": 通知 a/m/aws_cloudwatch_metric_alarm.new の行がありません",
		},
		"for_each の key を足して行を足さない": {
			map[string]string{module: strings.Replace(mainTF, "\t\tfailed =", "\t\tlate = {}\n\t\tfailed =", 1)},
			"通知 a/m/aws_cloudwatch_metric_alarm.many[late] の行がありません",
		},
		"通知の無い行が残る": {
			map[string]string{docFile: doc(append([]string{"a/m/aws_cloudwatch_metric_alarm.gone"}, validIDs...)...)},
			docFile + ":17: a/m/aws_cloudwatch_metric_alarm.gone は、env から使うユースケースが送る通知ではありません",
		},
		"訳にだけ行が無い": {
			map[string]string{otherDoc: doc(validIDs[1:]...)},
			otherDoc + ": 通知 a/m/aws_budgets_budget.b[ACTUAL-85] の行がありません",
		},
		"通知の表に印の無い行が在る": {
			map[string]string{docFile: doc(validIDs...) + "| 印の無い通知 | 3.2 |\n"},
			docFile + ":22: 通知の表の行に、識別子の印がありません",
		},
		"印が表の外に在る": {
			map[string]string{docFile: doc(validIDs...) + "\n<!-- notification: " + validIDs[0] + " -->\n"},
			docFile + ":23: 識別子の印が、節 2 の表の行の外に在ります",
		},
		"印が別の節の表に在る": {
			map[string]string{docFile: doc(validIDs...) + "\n## 3. 手順\n\n| a | b |\n| --- | --- |\n| x | <!-- notification: " + validIDs[0] + " --> |\n"},
			docFile + ":27: 識別子の印が、節 2 の表の行の外に在ります",
		},
		"印が表の見出しに在る": {
			map[string]string{docFile: doc(validIDs...) + "\n| a | <!-- notification: " + validIDs[0] + " --> |\n| --- | --- |\n"},
			docFile + ":23: 識別子の印が、節 2 の表の行の外に在ります",
		},
		"区切り行の無い `|` の行に印が在る": {
			map[string]string{docFile: doc(validIDs...) + "\n| a | b |\n| c | d |\n| x | <!-- notification: " + validIDs[0] + " --> |\n"},
			docFile + ":25: 識別子の印が、節 2 の表の行の外に在ります",
		},
		"列の数が見出しと区切りで違う": {
			map[string]string{docFile: doc(validIDs...) + "\n| a | b |\n| --- |\n| x | <!-- notification: " + validIDs[0] + " --> |\n"},
			docFile + ":25: 識別子の印が、節 2 の表の行の外に在ります",
		},
		"見出しのコードの中の `|` で、列の数が区切りと違う": {
			map[string]string{docFile: doc(validIDs...) + "\n| `a|b` | c |\n| --- | --- |\n| x | <!-- notification: " + validIDs[0] + " --> |\n"},
			docFile + ":25: 識別子の印が、節 2 の表の行の外に在ります",
		},
		"印が重ねたバッククォートのコードの中に在る": {
			map[string]string{docFile: strings.Replace(doc(validIDs...), "<!-- notification: "+validIDs[4]+" -->", "``<!-- notification: "+validIDs[4]+" -->`` <!-- notification: "+validIDs[0]+" -->", 1)},
			"通知 " + validIDs[4] + " の行がありません",
		},
		"コードを除くと印になる文字列が在る": {
			map[string]string{docFile: strings.Replace(doc(validIDs...), "<!-- notification: "+validIDs[4]+" -->", "<`x`!-- notification: "+validIDs[4]+" --> <!-- notification: "+validIDs[0]+" -->", 1)},
			"通知 " + validIDs[4] + " の行がありません",
		},
		"別の書き方で指すユースケースの通知の行が無い": {
			map[string]string{
				"env/dev/more.tf":    "module \"b\" {\n  source = \"../../usecases/./b\"\n}\n",
				"usecases/b/main.tf": "resource \"aws_scheduler_schedule\" \"x\" {\n  a = var.topic_arn\n}\n",
			},
			"通知 b/aws_scheduler_schedule.x の行がありません",
		},
		"引用符の無いラベルの送り手の行が無い": {
			map[string]string{module: mainTF + "\nresource aws_scheduler_schedule \"x\" {\n  a = var.topic_arn\n}\n"},
			"通知 a/m/aws_scheduler_schedule.x の行がありません",
		},
		"印がインラインコードの中に在る": {
			map[string]string{docFile: strings.Replace(doc(validIDs...), "<!-- notification: "+validIDs[4]+" -->", "`<!-- notification: "+validIDs[4]+" -->` <!-- notification: "+validIDs[0]+" -->", 1)},
			"通知 " + validIDs[4] + " の行がありません",
		},
		"印がコードの例の中に在る": {
			map[string]string{docFile: doc(validIDs...) + "\n```text\n| a | b |\n| --- | --- |\n| x | <!-- notification: " + validIDs[0] + " --> |\n```\n"},
			docFile + ":26: 識別子の印が、節 2 の表の行の外に在ります",
		},
		"env から使わないユースケースの行が在る": {
			map[string]string{
				"usecases/b/main.tf": "resource \"aws_cloudwatch_metric_alarm\" \"x\" {\n  alarm_actions = [var.notify_topic_arn]\n}\n",
				docFile:              doc(append([]string{"b/aws_cloudwatch_metric_alarm.x"}, validIDs...)...),
			},
			"b/aws_cloudwatch_metric_alarm.x は、env から使うユースケースが送る通知ではありません",
		},
	}
	for name, tc := range violations {
		t.Run("違反: "+name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			err := run(nil, tree(t, tc.files), &out)
			require.ErrorIs(t, err, errViolations)
			assert.Equal(t, 1, exitCode(err))
			assert.Equal(t, 1, strings.Count(out.String(), "\n"), out.String())
			assert.Contains(t, out.String(), tc.want)
		})
	}

	broken := map[string]struct {
		files map[string]string
		want  error
	}{
		"印が1つも無い":   {map[string]string{docFile: "# 手順書\n\n## 2. 通知\n"}, errNone},
		"節 2 が無い":   {map[string]string{docFile: strings.Replace(doc(validIDs...), "## 2. ", "## 4. ", 1)}, errShape},
		"印の形が崩れている": {map[string]string{docFile: doc(validIDs...) + "| x | <!-- notification:a --> |\n"}, errShape},
		"崩れた印と、コメントを除くと同じ形になる文字列が在る": {map[string]string{docFile: doc(validIDs...) + "| x | <!-- notification: " + validIDs[0] + " --> <!-- notification:a --> <<!-- x -->!-- notification:a --> |\n"}, errShape},
		"手順書が無い":                    {map[string]string{docFile: ""}, errRead},
		"env の .tf が無い":             {map[string]string{"env/dev/main.tf": "", "env/dev/README.md": "x"}, errNone},
		"env が無い":                   {map[string]string{"env/dev/main.tf": ""}, errRead},
		"env がユースケースを使わない":          {map[string]string{"env/dev/main.tf": "module \"m\" {\n  source = \"../../modules/s3\"\n}\n"}, errNone},
		"module の source がリテラルでない":  {map[string]string{"env/dev/main.tf": "module \"m\" {\n  source = var.s\n}\n"}, errShape},
		"送る通知が1つも無い":                {map[string]string{module: "locals {}\n"}, errNone},
		"HCL として読めない":               {map[string]string{module: "resource {"}, errRead},
		"JSON の構文の Terraform":       {map[string]string{"usecases/a/x.tf.json": "{}"}, errRead},
		"知らない型が Topic の変数を参照する":     {map[string]string{module: mainTF + "\nresource \"aws_config_delivery_channel\" \"x\" {\n  sns_topic_arn = var.notify_topic_arn\n}\n"}, errUnknown},
		"送り手が Topic の変数を参照しない":      {map[string]string{module: alarm("  alarm_actions = [local.topic]")}, errShape},
		"for_each を読めない":            {map[string]string{module: alarm("  for_each = toset(var.x)\n  alarm_actions = [var.notify_topic_arn]")}, errShape},
		"for_each の参照が輪になる":         {map[string]string{module: alarm("  for_each = aws_cloudwatch_metric_alarm.new\n  alarm_actions = [var.notify_topic_arn]")}, errShape},
		"for_each の object が空":      {map[string]string{module: alarm("  for_each = {}\n  alarm_actions = [var.notify_topic_arn]")}, errNone},
		"count を持つ送り手が gates に無い":   {map[string]string{module: alarm("  count = 1\n  alarm_actions = [var.notify_topic_arn]")}, errShape},
		"Budgets の2つの通知が同じ識別子になる":   {map[string]string{module: strings.Replace(strings.Replace(mainTF, "FORECASTED", "ACTUAL", 1), "= 100", "= 85", 1)}, errShape},
		"呼び出した module が無い":          {map[string]string{"usecases/a/more.tf": "module \"x\" {\n  source = \"./internal/x\"\n}\n"}, errRead},
		"呼び出した module に .tf が無い":    {map[string]string{"usecases/a/more.tf": "module \"x\" {\n  source = \"./internal/x\"\n}\n", "usecases/a/internal/x/README.md": "x"}, errNone},
		"外の module を呼ぶ":             {map[string]string{"usecases/a/more.tf": "module \"x\" {\n  source = \"example/x/aws\"\n}\n"}, errShape},
		"module の呼び出しが輪になる":         {map[string]string{"usecases/a/more.tf": "module \"x\" {\n  source = \"../a\"\n}\n"}, errShape},
		"for_each の key が式":         {map[string]string{module: alarm("  for_each = { (var.k) = 1 }\n  alarm_actions = [var.notify_topic_arn]")}, errShape},
		"Budgets の dynamic":         {map[string]string{module: strings.Replace(mainTF, "\tnotification {", "\tdynamic \"notification\" {", 1)}, errShape},
		"env がユースケースの中の module を呼ぶ": {map[string]string{"env/dev/main.tf": envMain + "module \"b\" {\n  source = \"../../usecases/a/internal/m\"\n}\n"}, errShape},
		"構文の木だけが見つける送り手":            {map[string]string{module: mainTF + "\nresource \"aws_scheduler\\u005fschedule\" \"x\" {\n  a = var.topic_arn\n}\n"}, errCount},
		"構文の木だけが見つける env の呼び出し":     {map[string]string{"env/dev/main.tf": "module \"a\" {\n  source = \"${\"../../usecases/a\"}\"\n}\n"}, errCount},
		"呼び出した module の直下に .tf が無く、下の階層にだけ在る": {map[string]string{"usecases/a/more.tf": "module \"x\" {\n  source = \"./internal/x\"\n}\n", "usecases/a/internal/x/y/main.tf": "locals {}\n"}, errNone},
		"同じ address が2つ在る": {map[string]string{module: mainTF + "\nresource \"aws_scheduler_schedule\" \"s\" {\n  target {\n    arn = var.topic_arn\n  }\n}\n"}, errShape},
	}
	for name, tc := range broken {
		t.Run("成功で終えない: "+name, func(t *testing.T) {
			t.Parallel()
			err := run(nil, tree(t, tc.files), &bytes.Buffer{})
			require.ErrorIs(t, err, tc.want)
			assert.Equal(t, 2, exitCode(err))
		})
	}

	t.Run("字下げ・コメント・括弧・ヒアドキュメントが在っても、2つの経路が同じ行を見つける", func(t *testing.T) {
		t.Parallel()
		tf := strings.Replace(mainTF, `resource "aws_scheduler_schedule"`, `  /* x */ resource "aws_scheduler_schedule"`, 1)
		tf += "\nlocals {\n  doc = <<-EOT\nresource \"aws_cloudwatch_metric_alarm\" \"x\" {\nEOT\n}\n"
		require.NoError(t, run(nil, tree(t, map[string]string{
			module:            tf,
			"env/dev/main.tf": "module \"a\" { source = (\"../../usecases/a\") }\nlocals {\n  x = { source = \"../../usecases/b\" }\n}\n",
		}), &bytes.Buffer{}))
	})

	t.Run("行末のコメントの次の行の宣言を、2つの経路が見つける", func(t *testing.T) {
		t.Parallel()
		tf := strings.ReplaceAll(strings.ReplaceAll(mainTF, "}\n\n", "}\n"), "}\n", "} # x\n")
		require.Contains(t, tf, "} # x\nresource")
		require.NoError(t, run(nil, tree(t, map[string]string{
			module:            tf,
			"env/dev/main.tf": "module \"a\" {\n  x = 1 // x\n  source = \"../../usecases/a\"\n}\n",
		}), &bytes.Buffer{}))
	})

	t.Run("括弧の中で改行した source を、2つの経路が見つける", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, run(nil, tree(t, map[string]string{
			"env/dev/main.tf": "module \"a\" {\n  source = ( # x\n    \"../../usecases/a\"\n  )\n}\n",
		}), &bytes.Buffer{}))
	})

	t.Run("コメントを除くとできる印の形は、同じ行の印を打ち消さない", func(t *testing.T) {
		t.Parallel()
		marker := "<!-- notification: " + validIDs[4] + " -->"
		require.NoError(t, run(nil, tree(t, map[string]string{
			docFile: strings.Replace(doc(validIDs...), marker, "<<!-- x -->!-- notification: "+validIDs[4]+" --> "+marker, 1),
		}), &bytes.Buffer{}))
	})

	t.Run("コードの外の印は、同じ行に重ねたバッククォートが在っても読む", func(t *testing.T) {
		t.Parallel()
		marker := "<!-- notification: " + validIDs[4] + " -->"
		require.NoError(t, run(nil, tree(t, map[string]string{
			docFile: strings.Replace(doc(validIDs...), marker, "``x`` "+marker, 1),
		}), &bytes.Buffer{}))
	})

	t.Run("呼び出しを外した module の通知は、残った行が違反になる", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		err := run(nil, tree(t, map[string]string{
			"usecases/a/main.tf": "resource \"aws_scheduler_schedule\" \"r\" {\n  a = var.topic_arn\n}\n",
			docFile:              doc(append([]string{"a/aws_scheduler_schedule.r"}, validIDs...)...),
		}), &out)
		require.ErrorIs(t, err, errViolations)
		assert.Equal(t, len(validIDs), strings.Count(out.String(), "送る通知ではありません"))
	})

	for _, file := range []string{module, docFile, otherDoc} {
		t.Run("読めないファイルは成功で終えない: "+file, func(t *testing.T) {
			t.Parallel()
			testenv.RequireNonRoot(t, "権限で読めないファイルを作れない")
			base := tree(t, map[string]string{otherDoc: doc(validIDs...)})
			require.NoError(t, os.Chmod(filepath.Join(base, filepath.FromSlash(file)), 0))
			err := run(nil, base, &bytes.Buffer{})
			require.ErrorIs(t, err, errRead)
			assert.Equal(t, 2, exitCode(err))
		})
	}

	t.Run("引数を渡すと使い方の誤り", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, run([]string{"x"}, tree(t, nil), &bytes.Buffer{}), errUsage)
	})

	t.Run("書けなければ失敗する", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, run(nil, tree(t, nil), failWriter{}), errWriteFixture)
		require.ErrorIs(t, run(nil, tree(t, map[string]string{docFile: doc(validIDs[1:]...)}), failWriter{}), errWriteFixture)
	})
}

// expansions に載る resource は、for_each の式でなく、名指した locals の key で数える。呼び出しごとに別の通知である。
func Test_run_expansions(t *testing.T) {
	t.Parallel()

	const (
		landing = "usecases/audit-evidence/internal/landing/alarm.tf"
		config  = "audit-evidence/config_landing/aws_cloudwatch_metric_alarm.replication"
		guard   = "audit-evidence/guardduty_landing/aws_cloudwatch_metric_alarm.replication"
	)
	files := func(tf string, ids ...string) map[string]string {
		return map[string]string{
			"env/dev/main.tf": envMain + "module \"e\" {\n  source = \"../../usecases/audit-evidence\"\n}\n",
			"usecases/audit-evidence/main.tf": "module \"config_landing\" {\n  source = \"./internal/landing\"\n}\n" +
				"module \"guardduty_landing\" {\n  source = \"./internal/landing\"\n}\n",
			landing: tf,
			docFile: doc(slices.Concat(ids, validIDs)...),
		}
	}
	const replication = `locals {
	replication_alarms = { failed = {}, delayed = {} }
	replication_rules = local.guardduty == null ? [{ id = "config-to-vault", prefix = "AWSLogs/" }] : [
		for a in local.finding_accounts : { id = "guardduty-to-vault-${a}", prefix = "AWSLogs/${a}/GuardDuty/" }
	]
	rule_alarms = merge([for r in local.replication_rules : {
		for kind, a in local.replication_alarms : (local.guardduty == null ? kind : "${trimprefix(r.id, "guardduty-to-vault-")}-${kind}") => merge(a, { rule_id = r.id })
	}]...)
}
resource "aws_cloudwatch_metric_alarm" "replication" {
	for_each      = local.rule_alarms
	alarm_actions = [var.notify_topic_arn]
}
`
	all := []string{config + "[failed]", config + "[delayed]", guard + "[failed]", guard + "[delayed]"}

	t.Run("locals の key に展開し、同じ行が複数在ってよい", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, run(nil, tree(t, files(replication, slices.Concat(all, all[:1])...)), &bytes.Buffer{}))
	})

	t.Run("片方の呼び出しの行だけが無ければ違反になる", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		require.ErrorIs(t, run(nil, tree(t, files(replication, all[:2]...)), &out), errViolations)
		assert.Contains(t, out.String(), "通知 "+all[2]+" の行がありません")
		assert.Contains(t, out.String(), "通知 "+all[3]+" の行がありません")
	})

	broken := map[string][2]string{
		"種類の locals が無い":   {"\treplication_alarms = {", "\tother = {"},
		"展開の locals が無い":   {"\trule_alarms = merge", "\tother = merge"},
		"展開の式にだけ種類が足されている": {"a in local.replication_alarms", "a in merge(local.replication_alarms, { extra = {} })"},
		"規則の ID の接頭辞が違う":   {`id = "guardduty-to-vault-`, `id = "gd-to-vault-`},
		"for_each の式が違う":   {"= local.rule_alarms", "= local.replication_alarms"},
		"当たる resource が無い": {`"replication" {`, `"renamed" {`},
	}
	for name, edit := range broken {
		t.Run("数え方の前提が崩れれば失敗する: "+name, func(t *testing.T) {
			t.Parallel()
			require.Contains(t, replication, edit[0])
			tf := strings.Replace(replication, edit[0], edit[1], 1)
			err := run(nil, tree(t, files(tf, all...)), &bytes.Buffer{})
			require.ErrorIs(t, err, errShape)
			assert.Equal(t, 2, exitCode(err))
		})
	}
}

// gates に載る resource は、env の入力が true の呼び出しが在るときだけ数える。
func Test_run_gates(t *testing.T) {
	t.Parallel()

	const (
		id    = "ops-notification/heartbeat/aws_scheduler_schedule.us_east_1"
		sched = `locals {
	us_east_1_count = var.us_east_1_name == null ? 0 : 1
}
resource "aws_scheduler_schedule" "us_east_1" {
	count = local.us_east_1_count
	a     = var.us_east_1_topic_arn
}
`
		on  = "notify_global_metric_alarms = true"
		off = "notify_global_metric_alarms = false"
	)
	const args = "locals {\n  heartbeat_args = {\n    us_east_1_name = \"${local.name_prefix}-ops-us-east-1\"\n  }\n}\n"
	const input = "var.notify_global_metric_alarms ? local.heartbeat_args.us_east_1_name : null"
	build := func(caller, arg, tf string, inputs []string, ids ...string) map[string]string {
		var env strings.Builder
		env.WriteString(envMain)
		for i, in := range inputs {
			fmt.Fprintf(&env, "module \"o%d\" {\n  source = \"../../usecases/ops-notification\"\n  %s\n}\n", i, in)
		}

		return map[string]string{
			"env/dev/main.tf":                                      env.String(),
			"usecases/ops-notification/main.tf":                    caller + "module \"heartbeat\" {\n  source = \"./internal/heartbeat\"\n  us_east_1_name = " + arg + "\n}\n",
			"usecases/ops-notification/internal/heartbeat/main.tf": tf,
			docFile: doc(slices.Concat(ids, validIDs)...),
		}
	}

	files := func(tf string, inputs []string, ids ...string) map[string]string {
		return build(args, input, tf, inputs, ids...)
	}

	cases := map[string]struct {
		files map[string]string
		want  error
	}{
		"count がリテラルに変われば失敗する":          {files(strings.Replace(sched, "= local.us_east_1_count", "= 1", 1), []string{off}), errShape},
		"locals の式が変われば失敗する":            {files(strings.Replace(sched, "? 0 : 1", "? 1 : 0", 1), []string{off}), errShape},
		"渡す名前が null に変われば失敗する":          {build("locals {\n  heartbeat_args = { us_east_1_name = null }\n}\n", input, sched, []string{on}, id), errShape},
		"渡す名前が2つ在れば失敗する":                {build(strings.Replace(args, "\n  }\n}", "\n    us_east_1_name = null\n  }\n}", 1), input, sched, []string{on}, id), errShape},
		"渡す object に読めない key が在れば失敗する":  {build(strings.Replace(args, "\n  }\n}", "\n    (var.k) = null\n  }\n}", 1), input, sched, []string{on}, id), errShape},
		"渡す object の key が null なら失敗する": {build(strings.Replace(args, "\n  }\n}", "\n    (true ? null : \"x\") = 0\n  }\n}", 1), input, sched, []string{on}, id), errShape},
		"渡す名前の定義が無ければ失敗する":              {build("", input, sched, []string{on}, id), errShape},
		"呼び出しの引数が変われば失敗する":              {build(args, "local.heartbeat_args.us_east_1_name", sched, []string{off}), errShape},
		"どの env も置かなければ、行は要らない":         {files(sched, []string{off, off}), nil},
		"どの env も置かないのに行が在る":            {files(sched, []string{off, off}, id), errViolations},
		"1つの env が置けば、行が要る":             {files(sched, []string{off, on}), errViolations},
		"1つの env が置き、行が在る":              {files(sched, []string{off, on}, id), nil},
		"入力が無ければ失敗する":                   {files(sched, []string{off, ""}), errShape},
		"入力が bool でなければ失敗する":            {files(sched, []string{`notify_global_metric_alarms = "yes"`}), errShape},
		"入力がリテラルでなければ失敗する":              {files(sched, []string{"notify_global_metric_alarms = var.x"}), errShape},
		"当たる resource が無ければ失敗する":        {files("locals {}\n", []string{off}), errShape},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := run(nil, tree(t, tc.files), &bytes.Buffer{})
			if tc.want == nil {
				require.NoError(t, err)

				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func Test_sameLines(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		found, scanned []int
		want           error
	}{
		"順が違っても同じ行なら通る":   {[]int{3, 1}, []int{1, 3}, nil},
		"どちらも無ければ通る":      {nil, nil, nil},
		"構文の木だけが見つけた行が在る": {[]int{1, 3}, []int{1}, errCount},
		"字句だけが見つけた行が在る":   {[]int{1}, []int{1, 3}, errCount},
		"件数は同じで行が違う":      {[]int{1, 3}, []int{1, 4}, errCount},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := sameLines("x.tf", tc.found, tc.scanned)
			if tc.want == nil {
				require.NoError(t, err)

				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}
}

// body は、HCL の src を x.tf という名前で構文の木にする。
func body(t *testing.T, src string) *hclsyntax.Body {
	t.Helper()
	f, diags := hclsyntax.ParseConfig([]byte(src), "x.tf", hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags)
	b, ok := f.Body.(*hclsyntax.Body)
	require.True(t, ok)

	return b
}

// mod は、HCL の src を読んだ、識別子が id の module を返す。
func mod(t *testing.T, id, src string) *module {
	t.Helper()
	m := &module{id: id, resources: map[string]*hclsyntax.Block{}, locals: map[string]hclsyntax.Expression{}, srcs: map[string][]byte{"x.tf": []byte(src)}}
	require.NoError(t, m.add(body(t, src)))

	return m
}

func Test_exitCode(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, exitCode(nil))
	assert.Equal(t, 1, exitCode(xerrors.Wrap(errViolations, "x")))
	assert.Equal(t, 2, exitCode(errNone))
	assert.Equal(t, 2, exitCode(errWriteFixture))
}

func Test_docFiles(t *testing.T) {
	t.Parallel()

	t.Run("同じ名前で始まる Markdown だけを足す", func(t *testing.T) {
		t.Parallel()
		got, err := docFiles(tree(t, map[string]string{
			otherDoc: "x",
			"docs/setup/notification-response.xx.txt": "x",
			"docs/setup/notification-response-old.md": "x",
			"docs/setup/other.md":                     "x",
		}))
		require.NoError(t, err)
		assert.Equal(t, []string{docFile, otherDoc}, got)
	})

	t.Run("ディレクトリが無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := docFiles(t.TempDir())
		require.ErrorIs(t, err, errRead)
	})
}

func Test_checkDoc(t *testing.T) {
	t.Parallel()

	base := tree(t, nil)

	t.Run("対応していれば崩れは無い", func(t *testing.T) {
		t.Parallel()
		got, err := checkDoc(base, docFile, validIDs)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("宣言だけに在る通知と、表だけに在る通知を返す", func(t *testing.T) {
		t.Parallel()
		got, err := checkDoc(base, docFile, append([]string{"a/x.y"}, validIDs[1:]...))
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Contains(t, got[0], validIDs[0]+" は、env から使うユースケースが送る通知ではありません")
		assert.Contains(t, got[1], "通知 a/x.y の行がありません")
	})

	t.Run("文書が無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := checkDoc(base, "docs/none.md", validIDs)
		require.ErrorIs(t, err, errRead)
	})
}

func Test_docTable_enter(t *testing.T) {
	t.Parallel()

	d := &docTable{}
	for _, tc := range []struct {
		line      string
		text      bool
		inSection bool
		at        int
		table     bool
	}{
		{"## 1. x", true, false, 0, false},
		{sectionStart + "x", false, false, 0, false},
		{sectionStart + "x", true, true, 0, false},
		{"| a | b |", true, true, 1, false},
		{"| - | - |", true, true, 2, true},
		{"| 1 | 2 |", true, true, 3, true},
		{"| 1 | 2 |", false, true, 0, false},
		{"| a | b |", true, true, 1, false},
		{"| - |", true, true, 2, false},
		{"## 3. x", true, false, 0, false},
	} {
		d.enter(tc.line, tc.text)
		assert.Equal(t, []any{tc.inSection, tc.at, tc.table}, []any{d.inSection, d.line, d.table}, tc.line)
	}
	assert.Equal(t, 1, d.sections)
}

func Test_docTable_read(t *testing.T) {
	t.Parallel()

	d := &docTable{rel: "x.md", declared: []string{"a"}, inSection: true, table: true, line: 2}
	d.read(4, []string{"a"})
	assert.Equal(t, []string{"x.md:4: 識別子の印が、節 2 の表の行の外に在ります"}, d.problems)
	assert.Empty(t, d.rows)
	d.line, d.problems = 3, nil
	d.read(5, nil)
	assert.False(t, d.marked)
	d.read(6, []string{"a", "b"})
	assert.True(t, d.marked)
	assert.Equal(t, []string{"a", "b"}, d.rows)
	assert.Equal(t, []string{"x.md:5: 通知の表の行に、識別子の印がありません"}, d.bare)
	assert.Equal(t, []string{"x.md:6: b は、env から使うユースケースが送る通知ではありません"}, d.problems)
}

func Test_docTable_flush(t *testing.T) {
	t.Parallel()

	for marked, want := range map[bool][]string{true: {"bare"}, false: nil} {
		d := &docTable{line: 3, table: true, marked: marked, bare: []string{"bare"}}
		d.flush()
		assert.Equal(t, &docTable{problems: want}, d)
	}
}

func Test_markers(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		line string
		want []string
		ok   bool
	}{
		"印が無い":         {"| a | <!-- x --> |", nil, true},
		"2つ在る":         {"<!-- notification: a --> x <!-- notification: b -->", []string{"a", "b"}, true},
		"コードの中の印は数えない": {"`<!-- notification: a -->` <!-- notification: b -->", []string{"b"}, true},
		"コードの中なら崩れていてもよい": {"`<!-- notification:a -->`", nil, true},
		"崩れた印":    {"<!-- notification: b --> <!-- notification:a -->", nil, false},
		"閉じていない印": {"<!-- notification: a", nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := markers(tc.line)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func Test_cells(t *testing.T) {
	t.Parallel()

	for row, want := range map[string]int{"| a | b |": 2, "| a | b": 2, "| a |": 1, `| a \| b | c |`: 2, "| `a|b` | c |": 3} {
		assert.Equal(t, want, cells(row), row)
	}
}

func Test_usedUsecases(t *testing.T) {
	t.Parallel()

	t.Run("同じユースケースの呼び出しをまとめ、ほかの module を除く", func(t *testing.T) {
		t.Parallel()
		got, err := usedUsecases(tree(t, map[string]string{
			"env/stg/main.tf": "module \"x\" {\n  source = \"../../usecases/./a\"\n}\nmodule \"y\" {\n  source = \"../../modules/s3\"\n}\n",
		}))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Len(t, got["a"], 2)
	})

	t.Run("1つも使わなければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := usedUsecases(tree(t, map[string]string{"env/dev/main.tf": "locals {}\n"}))
		require.ErrorIs(t, err, errNone)
	})
}

func Test_scanTokens(t *testing.T) {
	t.Parallel()

	var got []string
	scanTokens([]byte("a \"b\" { x = ( # c\n 1 )\n  y { z = 2 } // d\n}\n/* e */ f = 3\n"), func(ts hclsyntax.Tokens, depth int, top string) {
		if ts[0].Type == hclsyntax.TokenIdent {
			got = append(got, fmt.Sprintf("%s:%d:%s", ts[0].Bytes, depth, top))
		}
	})
	assert.Equal(t, []string{"a:0:a", "x:1:a", "y:1:a", "z:2:a", "f:0:f"}, got)
}

func Test_senderLines(t *testing.T) {
	t.Parallel()

	src := "resource \"aws_scheduler_schedule\" \"a\" {\n}\nresource aws_budgets_budget \"b\" {\n}\nresource \"aws_sqs_queue\" \"c\" {\n}\nx {\n  resource \"aws_budgets_budget\" \"d\" {}\n}\ndata \"aws_budgets_budget\" \"e\" {\n}\n"
	assert.Equal(t, []int{1, 3}, senderLines([]byte(src)))
	assert.Empty(t, senderLines(nil))
}

func Test_callLines(t *testing.T) {
	t.Parallel()

	src := "module \"a\" {\n  source = \"../../usecases/a\"\n  x = {\n    source = \"../../usecases/b\"\n  }\n}\nmodule \"c\" {\n  source = \"../../modules/s3\"\n}\nlocals {\n  source = \"../../usecases/d\"\n}\n"
	assert.Equal(t, []int{2}, callLines([]byte(src), "env/dev"))
	assert.Empty(t, callLines([]byte(src), "env"))
}

func Test_notifications(t *testing.T) {
	t.Parallel()

	t.Run("識別子を辞書順に返す", func(t *testing.T) {
		t.Parallel()
		got, err := notifications(tree(t, nil), map[string][]*hclsyntax.Block{"a": nil})
		require.NoError(t, err)
		assert.Equal(t, validIDs, got)
	})

	t.Run("送る通知が無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := notifications(tree(t, map[string]string{"usecases/b/main.tf": "locals {}\n"}), map[string][]*hclsyntax.Block{"b": nil})
		require.ErrorIs(t, err, errNone)
	})
}

func Test_module_collect(t *testing.T) {
	t.Parallel()

	m := mod(t, "a", mainTF)
	all := map[string]bool{}
	require.NoError(t, m.collect(nil, map[string]bool{}, all))
	assert.Len(t, all, 5)
	require.ErrorIs(t, m.collect(nil, map[string]bool{}, all), errShape)
	require.ErrorIs(t, mod(t, "a", "resource \"aws_scheduler_schedule\" \"none\" {}\n").collect(nil, map[string]bool{}, all), errShape)
}

func Test_unseen(t *testing.T) {
	t.Parallel()

	require.NoError(t, unseen("a", nil))
	for _, u := range []string{"audit-evidence", "ops-notification"} {
		require.ErrorIs(t, unseen(u, nil), errShape)
		seen := map[string]bool{}
		for id := range expansions {
			seen[id] = true
		}
		for id := range gates {
			seen[id] = true
		}
		require.NoError(t, unseen(u, seen))
	}
}

func Test_modules(t *testing.T) {
	t.Parallel()

	got, err := modules(tree(t, nil), "usecases/a", &module{id: "a", srcs: map[string][]byte{}}, 0)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "a", got[0].id)
	assert.Nil(t, got[0].caller)
	assert.Equal(t, "a/m", got[1].id)
	assert.Same(t, got[0], got[1].caller)
	assert.Contains(t, got[1].resources, "aws_scheduler_schedule.s")
	assert.Contains(t, got[1].srcs, "usecases/a/main.tf")
}

func Test_module_add(t *testing.T) {
	t.Parallel()

	m := mod(t, "a", "resource \"t\" \"n\" {}\nmodule \"c\" {}\nlocals {\n  l = 1\n}\nvariable \"v\" {}\n")
	assert.Len(t, m.resources, 1)
	assert.Contains(t, m.resources, "t.n")
	assert.Len(t, m.calls, 1)
	assert.Contains(t, m.locals, "l")
	require.ErrorIs(t, m.add(body(t, "resource \"t\" \"n\" {}\n")), errShape)
	require.ErrorIs(t, m.add(body(t, "resource \"t\" {}\n")), errShape)
}

func Test_resourceType(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "aws_sqs_queue", resourceType("aws_sqs_queue.q"))
}

func Test_module_expand(t *testing.T) {
	t.Parallel()

	m := mod(t, "a", mainTF+"\nresource \"aws_unknown\" \"u\" {\n  x = var.topic_arn\n}\nresource \"aws_scheduler_schedule\" \"none\" {}\n")
	cases := map[string]struct {
		addr string
		want []string
		err  error
	}{
		"for_each の key ごと": {"aws_cloudwatch_metric_alarm.many", []string{"a/aws_cloudwatch_metric_alarm.many[failed]", "a/aws_cloudwatch_metric_alarm.many[sent]"}, nil},
		"1つだけ送る":            {"aws_scheduler_schedule.s", []string{"a/aws_scheduler_schedule.s"}, nil},
		"受け手":               {"aws_chatbot_slack_channel_configuration.c", nil, nil},
		"Topic に関わらない":      {"aws_sqs_queue.q", nil, nil},
		"知らない型":             {"aws_unknown.u", nil, errUnknown},
		"Topic を参照しない送り手":   {"aws_scheduler_schedule.none", nil, errShape},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := m.expand(tc.addr, nil, map[string]bool{})
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func Test_module_gated(t *testing.T) {
	t.Parallel()

	const id = "ops-notification/heartbeat/aws_scheduler_schedule.us_east_1"
	m := mod(t, "ops-notification/heartbeat", `locals {
	us_east_1_count = var.us_east_1_name == null ? 0 : 1
	heartbeat_args  = { us_east_1_name = "${local.name_prefix}-ops-us-east-1" }
}
module "heartbeat" {
	us_east_1_name = var.notify_global_metric_alarms ? local.heartbeat_args.us_east_1_name : null
}
resource "aws_scheduler_schedule" "us_east_1" {
	count = local.us_east_1_count
}
resource "aws_scheduler_schedule" "other" {
	count = 1
}
`)
	m.caller, m.call = m, m.calls[0]
	b := m.resources["aws_scheduler_schedule.us_east_1"]
	envs := body(t, "on {\n  notify_global_metric_alarms = true\n}\noff {\n  notify_global_metric_alarms = false\n}\ntext {\n  notify_global_metric_alarms = \"yes\"\n}\nnone {}\n").Blocks
	on, off, text, none := envs[0], envs[1], envs[2], envs[3]

	for name, tc := range map[string]struct {
		callers []*hclsyntax.Block
		want    bool
	}{
		"true の呼び出しが在る": {[]*hclsyntax.Block{on, off}, true},
		"false の呼び出しだけ": {[]*hclsyntax.Block{off, off}, false},
	} {
		got, err := m.gated(id, b, tc.callers)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
	for _, c := range []*hclsyntax.Block{text, none} {
		_, err := m.gated(id, b, []*hclsyntax.Block{on, c})
		require.ErrorIs(t, err, errShape, c.Type)
	}
	_, err := m.gated("a/b.c", b, []*hclsyntax.Block{on})
	require.ErrorIs(t, err, errShape)
	_, err = m.gated(id, m.resources["aws_scheduler_schedule.other"], []*hclsyntax.Block{on})
	require.ErrorIs(t, err, errShape)
}

func Test_module_check(t *testing.T) {
	t.Parallel()

	m := mod(t, "a", "locals {\n  l = [\n    1,\n  ]\n}\nresource \"t\" \"n\" {\n  count = local.l\n}\n")
	b := m.resources["t.n"]
	require.NoError(t, m.check(b, []pin{{"count", "local.l"}, {"local.l", "[ 1, ]"}}))
	for _, p := range []pin{{"count", "local.m"}, {"for_each", "local.l"}, {"local.none", "1"}, {"arg.x", "1"}, {"caller.x.y", "1"}} {
		require.ErrorIs(t, m.check(b, []pin{p}), errShape, p.where)
	}
}

func Test_module_lookup(t *testing.T) {
	t.Parallel()

	const src = "locals {\n  o = { k = 1 }\n}\nresource \"t\" \"n\" {\n  count = 1\n}\n"
	caller := mod(t, "a", src+"module \"m\" {\n  source = \"./m\"\n  arg    = 1\n}\n")
	m := mod(t, "a/m", src)
	b := m.resources["t.n"]
	for _, where := range []string{"arg.arg", "caller.o.k"} {
		assert.Nil(t, m.lookup(b, where), where)
	}
	m.caller, m.call = caller, caller.calls[0]
	for _, where := range []string{"count", "local.o", "arg.arg", "caller.o.k"} {
		assert.NotNil(t, m.lookup(b, where), where)
	}
	for _, where := range []string{"for_each", "local.x", "arg.count", "caller.o.x", "caller.x.k"} {
		assert.Nil(t, m.lookup(b, where), where)
	}
}

func Test_objectValue(t *testing.T) {
	t.Parallel()

	locals := mod(t, "a", "locals {\n  one = { a = 1, \"b\" = 2 }\n  two = { a = 1, a = 2 }\n  unread = { a = 1, (var.k) = 2 }\n  list = [1]\n}\n").locals
	assert.NotNil(t, objectValue(locals["one"], "a"))
	assert.NotNil(t, objectValue(locals["one"], "b"))
	assert.Nil(t, objectValue(locals["one"], "c"))
	for _, name := range []string{"two", "unread", "list"} {
		assert.Nil(t, objectValue(locals[name], "a"), name)
	}
}

func Test_module_keys(t *testing.T) {
	t.Parallel()

	t.Run("静的な文字列添字で local の object を参照する", func(t *testing.T) {
		t.Parallel()
		m := mod(t, "a", "locals {\n  o = { a = 1 }\n  ref = local[\"o\"]\n}\n")
		got, err := m.keys(m.locals["ref"], 0)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, got)
	})

	m := mod(t, "a", "locals {\n  o = { a = 1, \"b\" = 2 }\n  ref = local.o\n  loop = local.loop\n  empty = {}\n  set = toset([\"a\"])\n  deep = local.o.a\n}\nresource \"t\" \"n\" {\n  for_each = local.ref\n}\nlocals {\n  viares = t.n\n}\n")
	for _, name := range []string{"o", "ref", "viares"} {
		got, err := m.keys(m.locals[name], 0)
		require.NoError(t, err, name)
		assert.Equal(t, []string{"a", "b"}, got, name)
	}
	for name, want := range map[string]error{"loop": errShape, "empty": errNone, "set": errShape, "deep": errShape} {
		_, err := m.keys(m.locals[name], 0)
		require.ErrorIs(t, err, want, name)
	}
}

func Test_literalKeys(t *testing.T) {
	t.Parallel()

	locals := mod(t, "a", "locals {\n  ok = { a = 1, \"b\" = 2 }\n  none = {}\n  blank = { \"\" = 1 }\n  unread = { (var.k) = 1 }\n}\n").locals
	got, err := literalKeys(locals["ok"].(*hclsyntax.ObjectConsExpr))
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, got)
	for name, want := range map[string]error{"none": errNone, "blank": errShape, "unread": errShape} {
		_, err := literalKeys(locals[name].(*hclsyntax.ObjectConsExpr))
		require.ErrorIs(t, err, want, name)
	}
}

func Test_module_referred(t *testing.T) {
	t.Parallel()

	m := mod(t, "a", "locals {\n  o = {}\n  a = local.o\n  b = t.n\n  c = t.bare\n  d = local.o.x\n  e = local.x\n}\nresource \"t\" \"n\" {\n  for_each = {}\n}\nresource \"t\" \"bare\" {}\n")
	for name, want := range map[string]bool{"a": true, "b": true, "c": false, "d": false, "e": false} {
		got := m.referred(m.locals[name].(*hclsyntax.ScopeTraversalExpr).Traversal)
		assert.Equal(t, want, got != nil, name)
	}
}

func Test_budgetIDs(t *testing.T) {
	t.Parallel()

	got, err := budgetIDs("x", mod(t, "a", mainTF).resources["aws_budgets_budget.b"])
	require.NoError(t, err)
	assert.Equal(t, []string{"x[ACTUAL-85]", "x[FORECASTED-100]"}, got)

	const topic = "    a = var.topic_arn\n"
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"notification が無い": {"", errNone},
		"dynamic":          {"  dynamic \"notification\" {}\n", errShape},
		"Topic を参照しない":     {"  notification {\n    notification_type = \"ACTUAL\"\n    threshold = 1\n  }\n", errShape},
		"種類が無い":            {"  notification {\n" + topic + "    threshold = 1\n  }\n", errShape},
		"しきい値が式":           {"  notification {\n" + topic + "    notification_type = \"ACTUAL\"\n    threshold = var.x\n  }\n", errShape},
	} {
		_, err := budgetIDs("x", mod(t, "a", "resource \"t\" \"n\" {\n"+tc.body+"}\n").resources["t.n"])
		require.ErrorIs(t, err, tc.want, name)
	}
}

func Test_refersTopic(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]bool{
		"a = [var.topic_arn]\n":                       true,
		"a = var.x.notify_topic_arn\n":                true,
		"b {\n  c {\n    a = var.topic_arn\n  }\n}\n": true,
		"lifecycle {\n  a = var.topic_arn\n}\n":       false,
		"a = var.topic_arns\n":                        false,
		"a = local.topic_arn\n":                       false,
	} {
		assert.Equal(t, want, refersTopic(body(t, src)), src)
	}
}

func Test_isTopic(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]bool{
		"var.topic_arn": true, "var.notify.notify_topic_arn": true, "var.topic_arns": false, "local.topic_arn": false, "var.x[0]": false,
	} {
		expr, diags := hclsyntax.ParseExpression([]byte(src), "x", hcl.InitialPos)
		require.False(t, diags.HasErrors(), src)
		assert.Equal(t, want, isTopic(expr.Variables()[0]), src)
	}
}

func Test_literal(t *testing.T) {
	t.Parallel()

	b := body(t, "x {\n  s = \"a\"\n  n = 85.5\n  b = true\n  v = var.x\n  z = null\n  l = [1]\n}\n").Blocks[0]
	for name, want := range map[string]string{"s": "a", "n": "85.5", "b": "true"} {
		got, err := literal(b, name)
		require.NoError(t, err, name)
		assert.Equal(t, want, got)
	}
	for _, name := range []string{"v", "z", "l", "none"} {
		_, err := literal(b, name)
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_listTF(t *testing.T) {
	t.Parallel()

	t.Run("テストと参照用の root と .terraform を除く", func(t *testing.T) {
		t.Parallel()
		got, err := listTF(tree(t, map[string]string{
			"usecases/a/reference/main.tf":    "x",
			"usecases/a/.terraform/m/main.tf": "x",
			"usecases/a/README.md":            "x",
		}), "usecases/a")
		require.NoError(t, err)
		assert.Equal(t, []string{"usecases/a/internal/m/main.tf", "usecases/a/main.tf"}, got)
	})

	t.Run(".tf が無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := listTF(tree(t, nil), "docs")
		require.ErrorIs(t, err, errNone)
	})

	t.Run("symlink は失敗する", func(t *testing.T) {
		t.Parallel()
		base := tree(t, nil)
		require.NoError(t, os.Symlink("main.tf", filepath.Join(base, "env", "dev", "link.tf")))
		_, err := listTF(base, "env")
		require.ErrorIs(t, err, errRead)
	})
}

func Test_parse(t *testing.T) {
	t.Parallel()

	base := tree(t, map[string]string{"env/bad.tf": "x {"})
	b, src, err := parse(base, "env/dev/main.tf")
	require.NoError(t, err)
	assert.Equal(t, envMain, string(src))
	assert.Equal(t, "env/dev/main.tf", b.Blocks[0].TypeRange.Filename)
	for _, rel := range []string{"env/bad.tf", "env/none.tf"} {
		_, _, err := parse(base, rel)
		require.ErrorIs(t, err, errRead, rel)
	}
}

var errWriteFixture = xerrors.New("書けない")

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errWriteFixture }
