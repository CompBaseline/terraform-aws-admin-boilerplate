package main

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"scripts/lib/auditstage"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

// repoFromAuditRoot は、-usecase（env/log-archive）から見た、リポジトリ直下。
const repoFromAuditRoot = "../.."

var errNoWriterYet = xerrors.New("管理アカウントの書き手がまだ無い段です。書き手の後の確認は、管理アカウントの Config を足した後に実行します")

type auditProgress struct {
	tree  auditstage.Tree
	stage auditstage.Stage
}

// readAuditProgress は、宣言（readAuditDecl）と、組織の立ち上げの段を読む。段を決められないか、途中の木の配信元の宣言が管理アカウントと
// メンバーの全部でなければ [auditstage.ErrStage]。後者を通すと、宣言と Bucket Policy から同じ env が落ちた木が、一致として通る。
func readAuditProgress(o options) (auditDecl, auditProgress, error) {
	tree, err := auditstage.Read(o.readFile, o.readDir, path.Join(o.usecase, repoFromAuditRoot))
	if err != nil {
		return auditDecl{}, auditProgress{}, err
	}

	// root が無ければ監査の宣言も無いので、宣言の読み取りの失敗にせず、段の失敗として先に返す。
	if !tree.Placed(auditEnv) {
		return auditDecl{}, auditProgress{}, xerrors.Wrap(auditstage.ErrStage, auditEnv+" の root がまだありません")
	}

	d, err := readAuditDecl(o)
	if err != nil {
		return auditDecl{}, auditProgress{}, err
	}

	stage, err := tree.Stage(auditstage.Facts{GuardDuty: d.guardduty != nil, Reader: d.reader})
	if err != nil {
		return auditDecl{}, auditProgress{}, err
	}

	p := auditProgress{tree: tree, stage: stage}
	if stage == auditstage.Complete {
		return d, p, nil
	}

	missing, extra := setDiff(append(pendingenvs.Members(), managementEnv), d.configSources)
	if len(missing) > 0 || len(extra) > 0 {
		return auditDecl{}, auditProgress{}, xerrors.Wrapf(auditstage.ErrStage, "config_source_envs が、管理アカウントとメンバーの全部ではありません（無い env%s、知らない名前 %d 件）", listed(missing), len(extra))
	}

	return d, p, nil
}

// announce は、立ち上げの途中の木なら、どの段の形で確かめるかを出す。
func (p auditProgress) announce(r *report) {
	if p.stage != auditstage.Complete {
		fmt.Fprintf(r.w, "  立ち上げの途中の木です: %s\n", p.stage)
	}
}

// skipGuardDuty は、GuardDuty の書き手を渡さない木で、その受けの Bucket を確かめていないと出す。
func (p auditProgress) skipGuardDuty(r *report) {
	if p.stage == auditstage.Complete {
		fmt.Fprintln(r.w, "  GuardDuty の受けの Bucket は確かめていません（宣言の書き手に guardduty が無い）")

		return
	}

	r.unverified("GuardDuty の受けの Bucket（書き手をまだ渡していない）")
}

// checkVaultAlarm は、書き手の配信の前の、途絶の alarm を確かめる。配信が始まりうる段では、alarm がどの状態でも在りうるので、
// 状態の代わりに構成を見る。
func checkVaultAlarm(c *client, r *report, v auditVault, stage auditstage.Stage) error {
	if stage == auditstage.Complete || stage == auditstage.Vault {
		return checkAuditAlarm(c, r, v, "ALARM", "書き手の配信の前")
	}

	return checkAuditAlarmShape(c, r, v)
}

// checkAuditAlarmShape は、途絶の alarm の通知先と構成を確かめ、状態は確かめていないと出す。
func checkAuditAlarmShape(c *client, r *report, v auditVault) error {
	a, found, err := soleAuditAlarm(c, r, v)
	if err != nil {
		return err
	}

	if found {
		r.check(a.notifiesOnly(v.topicARN), alarmNotifiesLine)
		r.check(a.watchesDelivery(v.bucket), "alarm が、保管庫への1時間の書き込みが0件か欠けていることを見る構成")
	}

	r.unverified("配信の途絶の alarm の状態（発報は確かめていない）")

	return nil
}

// watchesDelivery は、alarm が保管庫への配信の途絶を見る構成であること（usecases/audit-evidence/internal/archive-bucket/alarm.tf）。
func (a metricAlarm) watchesDelivery(bucket string) bool {
	dimensions := slices.Clone(a.Dimensions)
	slices.SortFunc(dimensions, func(x, y alarmDimension) int { return strings.Compare(x.Name, y.Name) })

	return a.Namespace == "AWS/S3" && a.MetricName == "PutRequests" && a.Statistic == "Sum" && a.Unit == "" &&
		slices.Equal(dimensions, []alarmDimension{{Name: "BucketName", Value: bucket}, {Name: "FilterId", Value: "delivery"}}) &&
		a.Period == 3600 && a.Evaluations == 1 && a.Threshold != nil && *a.Threshold == 1 &&
		a.Comparison == "LessThanThreshold" && a.Missing == "breaching"
}

// checkTrailDelivery は、組織の trail が配信した object の保持を確かめる。trail の無い段では、確かめていないと出す。
func checkTrailDelivery(c *client, r *report, v auditVault, stage auditstage.Stage, prefix string, days int) error {
	if stage == auditstage.Config {
		r.unverified("組織の trail の配信と保持（trail がまだ無い）")

		return nil
	}

	return checkAuditObjectRetention(c, r, v, prefix, days)
}

// checkWriterAlarm は、書き手の配信の後の、途絶の alarm を確かめる。trail の無い段では配信が途切れうるので、状態は見ない。
func checkWriterAlarm(c *client, r *report, v auditVault, stage auditstage.Stage) error {
	if stage == auditstage.Config {
		return checkAuditAlarmShape(c, r, v)
	}

	return checkAuditAlarm(c, r, v, "OK", "書き手の配信の後")
}
