package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	b.WriteString("# 手順書\n\n| 役 | 担当 |\n| --- | --- |\n| 見る人 | 読む |\n\n| 通知 | 手順 |\n| --- | --- |\n")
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
			docFile + ":9: a/m/aws_cloudwatch_metric_alarm.gone は、env から使うユースケースが送る通知ではありません",
		},
		"訳にだけ行が無い": {
			map[string]string{otherDoc: doc(validIDs[1:]...)},
			otherDoc + ": 通知 a/m/aws_budgets_budget.b[ACTUAL-85] の行がありません",
		},
		"通知の表に印の無い行が在る": {
			map[string]string{docFile: doc(validIDs...) + "| 印の無い通知 | 3.2 |\n"},
			docFile + ":14: 通知の表の行に、識別子の印がありません",
		},
		"印が表の外に在る": {
			map[string]string{docFile: doc(validIDs...) + "\n<!-- notification: " + validIDs[0] + " -->\n"},
			docFile + ":15: 識別子の印が、表の行の外に在ります",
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
		"印が1つも無い":                  {map[string]string{docFile: "# 手順書\n"}, errNone},
		"印の形が崩れている":                {map[string]string{docFile: doc(validIDs...) + "| x | <!-- notification:a --> |\n"}, errShape},
		"手順書が無い":                   {map[string]string{docFile: ""}, errRead},
		"env の .tf が無い":            {map[string]string{"env/dev/main.tf": "", "env/dev/README.md": "x"}, errNone},
		"env が無い":                  {map[string]string{"env/dev/main.tf": ""}, errRead},
		"env がユースケースを使わない":         {map[string]string{"env/dev/main.tf": "module \"m\" {\n  source = \"../../modules/s3\"\n}\n"}, errNone},
		"module の source がリテラルでない": {map[string]string{"env/dev/main.tf": "module \"m\" {\n  source = var.s\n}\n"}, errShape},
		"送る通知が1つも無い":               {map[string]string{module: "locals {}\n"}, errNone},
		"HCL として読めない":              {map[string]string{module: "resource {"}, errRead},
		"JSON の構文の Terraform":      {map[string]string{"usecases/a/x.tf.json": "{}"}, errRead},
		"知らない型が Topic の変数を参照する":    {map[string]string{module: mainTF + "\nresource \"aws_config_delivery_channel\" \"x\" {\n  sns_topic_arn = var.notify_topic_arn\n}\n"}, errUnknown},
		"送り手が Topic の変数を参照しない":     {map[string]string{module: alarm("  alarm_actions = [local.topic]")}, errShape},
		"for_each を読めない":           {map[string]string{module: alarm("  for_each = toset(var.x)\n  alarm_actions = [var.notify_topic_arn]")}, errShape},
		"for_each の参照が輪になる":        {map[string]string{module: alarm("  for_each = aws_cloudwatch_metric_alarm.new\n  alarm_actions = [var.notify_topic_arn]")}, errShape},
		"for_each の object が空":     {map[string]string{module: alarm("  for_each = {}\n  alarm_actions = [var.notify_topic_arn]")}, errNone},
		"for_each の key が式":        {map[string]string{module: alarm("  for_each = { (var.k) = 1 }\n  alarm_actions = [var.notify_topic_arn]")}, errShape},
		"Budgets の dynamic":        {map[string]string{module: strings.Replace(mainTF, "  notification {", "  dynamic \"notification\" {", 1)}, errShape},
		"行の走査だけが数える resource":      {map[string]string{module: mainTF + "\nlocals {\n  doc = <<-EOT\nresource \"aws_cloudwatch_metric_alarm\" \"x\" {\nEOT\n}\n"}, errCount},
		"同じ address が2つ在る":         {map[string]string{module: mainTF + "\nresource \"aws_scheduler_schedule\" \"s\" {\n  target {\n    arn = var.topic_arn\n  }\n}\n"}, errCount},
	}
	for name, tc := range broken {
		t.Run("成功で終えない: "+name, func(t *testing.T) {
			t.Parallel()
			err := run(nil, tree(t, tc.files), &bytes.Buffer{})
			require.ErrorIs(t, err, tc.want)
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

// kindLocals に載る resource は、for_each の式でなく、名指した locals の key で数える。
func Test_run_kindLocals(t *testing.T) {
	t.Parallel()

	const (
		landing = "usecases/audit-evidence/internal/landing/alarm.tf"
		id      = "audit-evidence/landing/aws_cloudwatch_metric_alarm.replication"
	)
	files := func(tf string, ids ...string) map[string]string {
		return map[string]string{
			"env/dev/main.tf": envMain + "module \"e\" {\n  source = \"../../usecases/audit-evidence\"\n}\n",
			landing:           tf,
			docFile:           doc(append(ids, validIDs...)...),
		}
	}
	const replication = `locals {
  replication_alarms = { failed = {}, delayed = {} }
}
resource "aws_cloudwatch_metric_alarm" "replication" {
  for_each      = merge([for r in var.rules : { (r) = 1 }]...)
  alarm_actions = [var.notify_topic_arn]
}
`

	t.Run("locals の key に展開する", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, run(nil, tree(t, files(replication, id+"[failed]", id+"[delayed]", id+"[failed]")), &bytes.Buffer{}))
	})

	t.Run("locals が無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		tf := strings.Replace(replication, "replication_alarms", "other", 1)
		require.ErrorIs(t, run(nil, tree(t, files(tf, id+"[failed]")), &bytes.Buffer{}), errShape)
	})

	t.Run("当たる resource が無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		tf := strings.Replace(replication, `"replication"`, `"renamed"`, 1)
		tf = strings.Replace(tf, "merge([for r in var.rules : { (r) = 1 }]...)", "local.replication_alarms", 1)
		require.ErrorIs(t, run(nil, tree(t, files(tf, id+"[failed]")), &bytes.Buffer{}), errShape)
	})
}

var errWriteFixture = xerrors.New("書けない")

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errWriteFixture }
