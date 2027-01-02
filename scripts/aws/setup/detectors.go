package main

import (
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

// detectorID は、GuardDuty の detector の ID の形。12桁の数字だけの値（アカウントの ID）はこの形にならない。
var detectorID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// declaredDetectors は、log-archive の workload root（-usecase と同じ深さの env/ の下）の、GuardDuty の書き手の detector の
// ID を、リージョンごとに返す。書き手が無ければ nil。書き手が security でないか、ID が字面でなければ errDeclShape。
func declaredDetectors(o options) (map[string]string, error) {
	body, err := parseFile(o.readFile, path.Join(o.usecase, envRootsFromSectool, auditEnv, auditRootFile))
	if err != nil {
		return nil, err
	}

	module, err := singleModule(body, auditModule)
	if err != nil {
		return nil, err
	}

	if !isWritersLocal(module.Body.Attributes["writers"]) {
		return nil, xerrors.Wrap(errDeclShape, moduleSubject+auditModule+" の writers が local.audit_evidence_writers ではありません")
	}

	writer, err := guardDutyWriterObject(body)
	if err != nil || writer == nil {
		return nil, err
	}

	env, detectors, err := guardDutyEnvAndDetectors(writer)
	if err != nil {
		return nil, err
	}

	if env != securityEnv {
		return nil, xerrors.Wrap(errDeclShape, "audit_evidence_writers の guardduty の account_id が "+securityEnv+" のアカウントではありません")
	}

	if _, err := guardDutyDetectorRegions(detectors); err != nil {
		return nil, err
	}

	out := map[string]string{}

	for _, item := range detectors.Items {
		region := objectKey(item.KeyExpr)

		id := literalText(item.ValueExpr)
		if id == "" {
			return nil, xerrors.Wrap(errDeclShape, "guardduty の detectors の "+region+" の値が、空でない文字列の字面ではありません")
		}

		out[region] = id
	}

	return out, nil
}

// readDetectorIDs は、regions のそれぞれの detector がちょうど1つで、状態が want で、ID が detectorID の形であることを確かめ、
// ID をリージョンごとに返す。1つのリージョンでも満たさなければ nil（満たしたリージョンの ID も返さない）。
func readDetectorIDs(c *client, r *report, regions []string, want string) (map[string]string, error) {
	ids := map[string]string{}

	for _, region := range regions {
		det, n, err := readGuardDutyDetector(c, region)
		if err != nil {
			return nil, err
		}

		if n != 1 {
			r.ng(fmt.Sprintf("%s の detector がちょうど1つ在る（今: %d）", region, n))

			continue
		}

		r.check(det.status == want, region+" の detector が "+want+"（今: "+publicDetectorStatus(det.status)+"）")
		r.check(detectorID.MatchString(det.id), region+" の detector の ID が、小文字の16進の32桁の形")

		if det.status == want && detectorID.MatchString(det.id) {
			ids[region] = det.id
		}
	}

	if len(ids) != len(regions) {
		return nil, nil
	}

	return ids, nil
}

// publicDetectorStatus は、出力に載せる detector の状態。文書にある2つのほかの値は、応答の文字列をそのまま出さない。
func publicDetectorStatus(status string) string {
	if status == "ENABLED" || status == "DISABLED" {
		return status
	}

	return "ほかの値"
}

// showDetectors は、security のアカウントの資格情報で、宣言のリージョンのそれぞれの detector の ID を、env/log-archive/main.tf の
// detectors へ書く形で出す。宣言に detector の ID が在れば、実物と同じことも確かめる。違いがそれだけなら、直す値が分かるよう
// 実物の ID を出して NG にする。アカウント・個数・状態・ID の形のどれかが違えば、どのリージョンの ID も出さない。
func showDetectors(o options, c *client, w io.Writer, org organization) error {
	d, err := readGuardDutyDecl(o)
	if err != nil {
		return err
	}

	declared, err := declaredDetectors(o)
	if err != nil {
		return err
	}

	o.env = securityEnv

	partition, err := requireGuardDutyMember(o, c, org)
	if err != nil {
		return err
	}

	if err := requireSecurityAccount(o, c); err != nil {
		return err
	}

	regions := slices.Sorted(slices.Values(d.shape.regions[partition]))
	if len(regions) == 0 {
		return xerrors.Wrap(errDeclShape, "partition "+partition+" に、委任管理者の指定を置くリージョンの集合がありません")
	}

	if declared != nil && !slices.Equal(slices.Sorted(maps.Keys(declared)), regions) {
		return xerrors.Wrap(errDeclShape, "env/"+auditEnv+" の detectors のリージョンが、使うリージョン（"+strings.Join(regions, "・")+"）と違います")
	}

	want := "ENABLED"
	// sample:begin
	// 止める形（policies.tf の guardduty_on が false）では、DISABLED の detector を求める（security-tooling/ADR-0005 の
	// 「このリポジトリの運用」）。
	if d.off {
		want = "DISABLED"
	}
	// sample:end

	r := newReport(w, accountName(o.project, securityEnv)+" の GuardDuty の detector（"+strings.Join(regions, "・")+"）")

	ids, err := readDetectorIDs(c, r, regions, want)
	if err != nil {
		return err
	}

	if ids == nil {
		fmt.Fprintln(w, "  条件を満たさないリージョンが在るので、detector の ID を出しません")

		return r.result()
	}

	fmt.Fprintf(w, "# env/%s/main.tf の audit_evidence_writers の guardduty の detectors に書く値\n", auditEnv)

	for _, region := range regions {
		if err := writeUnmasked(w, fmt.Sprintf("  %q = %q\n", region, ids[region])); err != nil {
			return err
		}
	}

	if declared == nil {
		fmt.Fprintf(w, "  宣言の ID とは照らしていません（env/%s の書き手に guardduty が無い）\n", auditEnv)

		return r.result()
	}

	for _, region := range regions {
		r.check(declared[region] == ids[region], region+" の detector の ID が、env/"+auditEnv+" の宣言と同じ")
	}

	return r.result()
}

// writeUnmasked は、s を伏せずに書く。detector の ID は12桁続く数字を含みえて、伏せると値が壊れる。アカウントの ID を
// 含みうる文には使わない。
func writeUnmasked(w io.Writer, s string) error {
	if m, ok := w.(*maskWriter); ok {
		w = m.w
	}

	_, err := io.WriteString(w, s)

	return err
}
