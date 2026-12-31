package main

import (
	"fmt"
	"slices"
	"strings"

	"scripts/lib/cientry"
	"scripts/lib/xerrors"
)

const (
	ledgerWorkload     = "env/log-archive/"
	ledgerMain         = ledgerWorkload + "main.tf"
	ledgerTests        = ledgerWorkload + "tests/"
	ledgerWiring       = ledgerTests + "wiring.tftest.hcl"
	ledgerPolicyInput  = ledgerTests + "policy-input.tftest.hcl"
	ledgerWorkloadName = "log-archive-workload"
)

// auditCut は、log-archive の workload root のファイルの、外して戻すかたまり1つです。
type auditCut struct {
	file string
	path []string
}

// auditGroup は、log-archive の workload root から一緒に外し、一緒に戻すものです。cuts の1つ目は main.tf に在り、外した形かどうかを決めます。
type auditGroup struct {
	name string
	// step は、戻す監査の段。空なら、その入口はまだ無い。
	step  string
	cuts  []auditCut
	files []string
	// module は、Policy の宣言の、文書の組の行を外す module のアドレスです。空なら行は変えない。
	module string
	// mark は、外している間だけ Policy の宣言に在る印を、入れるか（on）外すかします。無ければ nil。
	mark func(src string, on bool) (string, error)
}

// 外すもののすべて。withholdAudit と restoreAudit の両方が、これだけを読みます。
var (
	// findingGroup は、GuardDuty の finding の受けです。finding を書く detector は、security のアカウントに後から置く。
	findingGroup = auditGroup{
		name: "GuardDuty の finding の受け",
		step: "config",
		cuts: []auditCut{
			{ledgerMain, []string{"locals.audit_evidence_writers", "audit_evidence_writers", "guardduty"}},
			{ledgerMain, []string{"locals.audit_evidence_writers", "guardduty_finding_account_ids"}},
			{ledgerWiring, []string{"run audit_evidence_writers", "assert local.audit_evidence_writers.guardduty.account_id"}},
			{ledgerWiring, []string{"run guardduty_finding_accounts_are_shared_accounts_without_retired"}},
			{ledgerWiring, []string{"run guardduty_writer_reaches_audit_evidence"}},
			{ledgerPolicyInput, []string{"override_resource module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket.this"}},
		},
		module: "module.audit_evidence.module.guardduty_landing[0]",
	}
	// readerGroup は、証跡を読む security のアカウントです。読む role は、security の workload root が作る。
	readerGroup = auditGroup{
		name: "証跡の読み手",
		step: "reader",
		cuts: []auditCut{{ledgerMain, []string{"module audit_evidence", "audit_reader_account_id"}}},
		mark: func(src string, on bool) (string, error) {
			return swapValue(src, "[]", fmt.Sprintf("[%q]", ledgerWorkloadName), on, "policy_plan", "audit_evidence_reader", "optional_roots")
		},
	}
	// ledgerGroup は、運用の台帳です。すべての env の role が書くので、env をすべて置いた後に足す。
	ledgerGroup = auditGroup{
		name: "運用の台帳",
		cuts: []auditCut{
			{ledgerMain, []string{"module ops_ledger"}},
			{ledgerMain, []string{"locals.ops_envs"}},
			{ledgerWorkload + "outputs.tf", []string{"output ops_ledger"}},
			{ledgerPolicyInput, []string{"override_resource module.ops_ledger.module.ledger_key.aws_kms_key.this"}},
			{ledgerPolicyInput, []string{"override_resource module.ops_ledger.module.ledger.aws_s3_bucket.this"}},
			{ledgerPolicyInput, []string{"override_resource module.ops_ledger.module.local_ledger[0].aws_s3_bucket.this"}},
			{ledgerPolicyInput, []string{"override_resource module.ops_ledger.module.local_ledger_key[0].aws_kms_key.this"}},
			{ledgerWiring, []string{ledgerOverride}},
			{ledgerTests + "wiring_account.tftest.hcl", []string{ledgerOverride}},
			{ledgerTests + "finops_wiring.tftest.hcl", []string{ledgerOverride}},
			{ledgerTests + "boundary_match.tftest.hcl", []string{ledgerOverride}},
			{ledgerTests + "account_baseline_wiring.tftest.hcl", []string{ledgerOverride}},
		},
		files:  []string{ledgerTests + "ops_ledger_wiring.tftest.hcl"},
		module: "module.ops_ledger",
		mark:   markUnplaced,
	}

	auditGroups = []auditGroup{findingGroup, readerGroup, ledgerGroup}
)

const ledgerOverride = "override_module module.ops_ledger"

// swapValue は、path の値を、on なら off の値から on の値へ、そうでなければ逆へ替えます。値が、替える前の値でなければ errShape。
func swapValue(src, off, on string, set bool, path ...string) (string, error) {
	from, to := off, on
	if !set {
		from, to = on, off
	}

	kids, _, err := children(src, path[:len(path)-1]...)
	if err != nil {
		return "", err
	}

	at := slices.IndexFunc(kids, func(k span) bool { return k.key == path[len(path)-1] })
	if at < 0 || squeezed(src[kids[at].value:kids[at].end]) != from {
		return "", xerrors.Wrapf(errShape, "%s が %s ではありません", strings.Join(path, "."), from)
	}

	return replaceValue(src, to, path...)
}

// markUnplaced は、台帳の宣言に、台帳をまだ置いていない印を入れるか外すかします。
func markUnplaced(src string, on bool) (string, error) {
	const key = "unplaced"

	where := []string{"policy_plan", "ops_ledger"}

	kids, _, err := children(src, where...)
	if err != nil {
		return "", err
	}

	if at := slices.IndexFunc(kids, func(k span) bool { return k.key == key }); on != (at < 0) || !on && src[kids[at].value:kids[at].end] != "true" {
		return "", xerrors.Wrapf(errShape, "%s の %s が、替える前の形ではありません", strings.Join(where, "."), key)
	}

	if on {
		return appendMember(src, fmt.Sprintf("%q: true", key), where...)
	}

	out, _, err := dropChildren(src, func(k, _ string) (bool, error) { return k == key, nil }, where...)

	return out, err
}

// resourcePolicies は、Policy の宣言の、log-archive の workload root の、resource と文書の組の一覧です。
var resourcePolicies = []string{"policy_plan", "workload_roots", ledgerWorkloadName, "resource_policies"}

// policyTargets は、src の組の行のうち、g の module の resource を指すものの target です。
func (g auditGroup) policyTargets(src string) ([]string, error) {
	kids, _, err := children(src, resourcePolicies...)
	if err != nil {
		return nil, err
	}

	ids, err := rowIDs(src, "target", kids)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(ids, func(id string) bool { return !strings.HasPrefix(id, g.module+".") }), nil
}

// withholdFile は、完成の形の file の中身 src から、g のものを外します。
func (g auditGroup) withholdFile(file, src string) (string, error) {
	var err error

	for _, c := range g.cuts {
		if c.file == file {
			if src, err = cutSegment(src, c.path...); err != nil {
				return "", err
			}
		}
	}

	if file != policyDeclFile {
		return src, nil
	}

	if g.module != "" {
		targets, err := g.policyTargets(src)
		if err != nil {
			return "", err
		}

		if len(targets) == 0 {
			return "", xerrors.Wrapf(errShape, "%s に、%s の行がありません", strings.Join(resourcePolicies, "."), g.module)
		}

		if src, err = dropByField(src, "target", targets, resourcePolicies...); err != nil {
			return "", err
		}
	}

	if g.mark != nil {
		return g.mark(src, true)
	}

	return src, nil
}

// restoreFile は、g のものを外した file の中身 src へ、complete の字面のまま戻します。
func (g auditGroup) restoreFile(file, src, complete string) (string, error) {
	var err error

	for _, c := range g.cuts {
		if c.file == file {
			if src, err = pasteSegment(src, complete, c.path...); err != nil {
				return "", err
			}
		}
	}

	if file != policyDeclFile {
		return src, nil
	}

	if g.module != "" {
		targets, err := g.policyTargets(complete)
		if err != nil {
			return "", err
		}

		if src, err = insertByField(src, complete, "target", targets, resourcePolicies...); err != nil {
			return "", err
		}
	}

	if g.mark != nil {
		return g.mark(src, false)
	}

	return src, nil
}

// changed は、g を外すか戻すと中身の変わるファイルです。
func (g auditGroup) changed() []string {
	var out []string
	for _, c := range g.cuts {
		out = append(out, c.file)
	}

	if g.module != "" || g.mark != nil {
		out = append(out, policyDeclFile)
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// withholdAudit は、完成の形で置いた log-archive の workload root と Policy の宣言から、groups を外します。外したものを戻して元の字面に
// ならなければ errShape。
func withholdAudit(t *tree, groups []auditGroup) error {
	for _, g := range groups {
		for _, file := range g.changed() {
			if err := t.edit(file, func(before string) (string, error) {
				after, err := g.withholdFile(file, before)
				if err != nil {
					return "", xerrors.Wrap(err, g.name)
				}

				back, err := g.restoreFile(file, after, before)
				if err != nil {
					return "", xerrors.Wrap(err, g.name)
				}

				return after, restored(before, back)
			}); err != nil {
				return err
			}
		}

		for _, file := range g.files {
			if err := t.remove(file); err != nil {
				return err
			}
		}
	}

	return nil
}

// restoreAudit は、groups を外した木へ、完成の木 complete のとおりに戻します。
func restoreAudit(t *tree, complete string, groups []auditGroup) error {
	for _, g := range groups {
		for _, file := range g.changed() {
			from, err := completeFile(t, complete, file)
			if err != nil {
				return err
			}

			if err := t.edit(file, func(s string) (string, error) { return g.restoreFile(file, s, from) }); err != nil {
				return xerrors.Wrap(err, g.name)
			}
		}

		for _, file := range g.files {
			body, err := completeFile(t, complete, file)
			if err != nil {
				return err
			}

			if err := t.create(file, body); err != nil {
				return err
			}
		}
	}

	return nil
}

// withheldGroups は、read で読む木の log-archive の workload root が外しているものを返します。
func withheldGroups(read func(file string) (string, error)) ([]auditGroup, error) {
	src, err := read(ledgerMain)
	if err != nil {
		return nil, err
	}

	var out []auditGroup

	for _, g := range auditGroups {
		has, err := hasSegment(src, g.cuts[0].path...)
		if err != nil {
			return nil, xerrors.Wrap(err, ledgerMain)
		}

		if !has {
			out = append(out, g)
		}
	}

	return out, nil
}

// heldGroups は、いまの木か、人が見終えた commit seen の木のどちらかで、log-archive の workload root が外しているものです。log-archive が
// placed に無ければ、比べるファイルが無いので空。
func heldGroups(t *tree, seen string, placed []string) ([]auditGroup, error) {
	if !slices.Contains(placed, cientry.LedgerEnv) {
		return nil, nil
	}

	reads := []func(string) (string, error){t.read}

	if seen != "" {
		was, err := placedAt(t, seen, cientry.LedgerEnv)
		if err != nil {
			return nil, err
		}

		if was {
			reads = append(reads, func(file string) (string, error) { return t.git("show", seen+":"+file) })
		}
	}

	var out []auditGroup

	for _, read := range reads {
		held, err := withheldGroups(read)
		if err != nil {
			return nil, err
		}

		for _, g := range held {
			if !slices.ContainsFunc(out, func(o auditGroup) bool { return o.name == g.name }) {
				out = append(out, g)
			}
		}
	}

	return out, nil
}

// auditFiles は、外して戻すかたまりを持つ、log-archive の workload root のファイルです。
func auditFiles() []string {
	var out []string

	for _, g := range auditGroups {
		for _, c := range g.cuts {
			out = append(out, c.file)
		}
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// keptGroups は、kept の env を置き終えた木で、まだ外しているものです。受けは security の前に、読み手はその後のほかの env の前に戻します。
// 台帳は、すべての env の後。
func keptGroups(kept []string) []auditGroup {
	switch {
	case !slices.Contains(kept, cientry.LedgerEnv):
		return nil
	case slices.ContainsFunc(kept, func(env string) bool { return slices.Contains(serviceEnvs, env) }):
		return []auditGroup{ledgerGroup}
	case slices.Contains(kept, securityEnv):
		return []auditGroup{readerGroup, ledgerGroup}
	default:
		return auditGroups
	}
}

// configKept は、kept の env を置き終えた木の管理アカウントが、account-baseline を呼ぶかを返します。呼ぶのは、配信先の log-archive を閉じた後、
// security を足す前からです。
func configKept(kept []string) bool {
	return slices.ContainsFunc(kept, func(env string) bool { return env != cientry.LedgerEnv })
}

// withholdKept は、-keep の木から、まだ足していない監査の配線を外します。
func withholdKept(t *tree, s scope) error {
	if !configKept(s.kept) {
		if err := editAdmin(t); err != nil {
			return err
		}
	}

	return withholdAudit(t, keptGroups(s.kept))
}

// plainAudit は、file の中身から、組織ごとに違う detector の ID と、groups のうち在るものを除きます。どちらかの木で外しているものを、両方の木で比べない
// ために使います。
func plainAudit(file, src string, groups []auditGroup) (string, error) {
	cuts := []auditCut{{ledgerMain, append(slices.Clone(findingGroup.cuts[0].path), "detectors")}}
	for _, g := range groups {
		cuts = append(cuts, g.cuts...)
	}

	for _, c := range cuts {
		if c.file != file {
			continue
		}

		has, err := hasSegment(src, c.path...)
		if err != nil {
			return "", err
		}

		if !has {
			continue
		}

		if src, err = cutSegment(src, c.path...); err != nil {
			return "", err
		}
	}

	return squeezedLines(src), nil
}
