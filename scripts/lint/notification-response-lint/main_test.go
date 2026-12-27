package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
			map[string]string{module: strings.Replace(mainTF, "    failed =", "    late = {}\n    failed =", 1)},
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
		"Budgets の dynamic":         {map[string]string{module: strings.Replace(mainTF, "  notification {", "  dynamic \"notification\" {", 1)}, errShape},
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
		"種類の locals が無い":   {"  replication_alarms = {", "  other = {"},
		"展開の locals が無い":   {"  rule_alarms = merge", "  other = merge"},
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
		env := envMain
		for i, in := range inputs {
			env += fmt.Sprintf("module \"o%d\" {\n  source = \"../../usecases/ops-notification\"\n  %s\n}\n", i, in)
		}

		return map[string]string{
			"env/dev/main.tf":                                      env,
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

var errWriteFixture = xerrors.New("書けない")

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errWriteFixture }
