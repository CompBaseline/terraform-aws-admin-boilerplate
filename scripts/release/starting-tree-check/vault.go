package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

const (
	vaultTests     = "env/log-archive/tests/"
	ledgerRootTest = vaultTests + "ops_ledger_wiring.tftest.hcl"
	ledgerOverride = "override_module {\n  target = module.ops_ledger\n}\n"
)

// vaultWithheld は、log-archive を置く段で、完成の木の workload root から外れているものの始まりの字面です。人が書き、道具とは共有しません。
var vaultWithheld = map[string][]string{
	vaultMain: {
		"  guardduty_finding_account_ids = ", "    guardduty = {\n", "  audit_reader_account_id = ", "locals {\n  ops_envs ",
		"module \"ops_ledger\" {\n",
	},
	"env/log-archive/outputs.tf": {"output \"ops_ledger\" {\n"},
	vaultTests + "policy-input.tftest.hcl": {
		"override_resource {\n  target          = module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket.this\n",
		"override_resource {\n  target          = module.ops_ledger.module.ledger_key.aws_kms_key.this\n",
		"override_resource {\n  target          = module.ops_ledger.module.ledger.aws_s3_bucket.this\n",
		"override_resource {\n  target          = module.ops_ledger.module.local_ledger[0].aws_s3_bucket.this\n",
		"override_resource {\n  target          = module.ops_ledger.module.local_ledger_key[0].aws_kms_key.this\n",
	},
	vaultTests + "wiring.tftest.hcl": {
		ledgerOverride, "  assert {\n    condition = local.audit_evidence_writers.guardduty.account_id == ",
		"run \"guardduty_finding_accounts_are_shared_accounts_without_retired\" {\n", "run \"guardduty_writer_reaches_audit_evidence\" {\n",
	},
	vaultTests + "account_baseline_wiring.tftest.hcl": {ledgerOverride},
	vaultTests + "boundary_match.tftest.hcl":          {ledgerOverride},
	vaultTests + "finops_wiring.tftest.hcl":           {ledgerOverride},
	vaultTests + "wiring_account.tftest.hcl":          {ledgerOverride},
}

// vaultFile は、完成の木のファイルの中身 src を、log-archive を置く段の形にします。コメントは比べないので除きます。
func vaultFile(src string, heads []string) (string, error) {
	src = withoutComments(src)

	for _, head := range heads {
		i := strings.Index(src, head)
		if i < 0 || strings.Count(src, head) != 1 {
			return "", xerrors.Wrapf(errHCL, "%q が %d 個です", strings.SplitN(head, "\n", 2)[0], strings.Count(src, head))
		}

		src = src[:i] + src[i+chunkEnd(src[i:]):]
	}

	return src, nil
}

// vaultFindings は、log-archive を置いた木の file が、完成の木の src から heads を外した形と違えば返します。
func vaultFindings(file, src, got string, heads []string) []string {
	want, err := vaultFile(src, heads)
	if err != nil {
		return []string{fmt.Sprintf("%s: 完成の木のファイルを読めません: %v", file, err)}
	}

	if line := differingLine(want, withoutComments(got)); line != "" {
		return []string{fmt.Sprintf("%s: log-archive を置く段の形と違います（%s）", file, line)}
	}

	return nil
}

// chunkEnd は、src の最初の行から始まるひとまとまりの長さです。行が括弧を開いて終わるなら、同じ字下げで閉じる行までです。
func chunkEnd(src string) int {
	first, _, _ := strings.Cut(src, "\n")
	if !strings.HasSuffix(first, "{") {
		return min(len(first)+1, len(src))
	}

	closing := "\n" + first[:len(first)-len(strings.TrimLeft(first, " "))] + "}\n"
	if i := strings.Index(src, closing); i >= 0 {
		return i + len(closing)
	}

	return len(src)
}

// withoutComments は、コメントだけの行を除きます。
func withoutComments(src string) string {
	var b strings.Builder

	for line := range strings.Lines(src) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			b.WriteString(line)
		}
	}

	return b.String()
}

// vaultDecl は、直前の木の Policy の宣言 src を、log-archive を置いた段の形にします。
func vaultDecl(src string) (string, error) {
	var v map[string]any
	if err := json.Unmarshal([]byte(src), &v); err != nil {
		return "", err
	}

	ledger, ok1 := dig(v, policyKey, ledgerKey).(map[string]any)
	reader, ok2 := dig(v, policyKey, "audit_evidence_reader").(map[string]any)
	row, ok3 := dig(v, policyKey, "workload_roots", vaultRow).(map[string]any)

	if !ok1 || !ok2 || !ok3 {
		return "", xerrors.New("監査の配線の行がありません")
	}

	rows, _ := row["resource_policies"].([]any)
	row["resource_policies"] = slices.DeleteFunc(rows, func(p any) bool {
		pair, _ := p.(map[string]any)
		target, _ := pair["target"].(string)

		return slices.Contains(slices.Concat(findingPairs, ledgerPairs), strings.TrimSuffix(target, ".this"))
	})
	ledger["unplaced"], reader["optional_roots"] = true, []any{vaultRow}

	b, err := json.Marshal(v)

	return string(b), err
}

// uncalledFindings は、必須の検査の宣言が、運用の台帳の usecase とその package を対象外へ移しただけの形でなければ返します。
func uncalledFindings(before, after tree) []string {
	const usecase, pkg = "ops-ledger", "plan.env_ops_ledger"

	var was, is any
	if bad := append(decode(before, releaseFile, &was), decode(after, releaseFile, &is)...); len(bad) != 0 {
		return bad
	}

	var out []string

	for key, name := range map[string]string{"excluded_usecases": usecase, "excluded_packages": pkg} {
		rows, _ := dig(is, key).(map[string]any)
		if reason, _ := rows[name].(string); reason == "" {
			out = append(out, fmt.Sprintf("%s: %s に %s がありません", releaseFile, key, name))
		}

		delete(rows, name)
	}

	called, _ := dig(was, "usecases").(map[string]any)
	if _, ok := called[usecase]; !ok {
		out = append(out, fmt.Sprintf("%s: 直前の木の usecases に %s がありません", releaseFile, usecase))
	}

	delete(called, usecase)

	if !reflect.DeepEqual(was, is) {
		out = append(out, fmt.Sprintf("%s: %s を対象外へ移すほかに、値が変わっています%s", releaseFile, usecase, firstDifference("", was, is)))
	}

	return out
}
