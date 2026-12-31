package main

import (
	"fmt"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

// gateRoots は、env の root の種類の、job の名前に付く部分です。
var gateRoots = []string{"identity", "workload"}

// credentialMarks は、AWS の認証を持つ job だけに在る字面です。
var credentialMarks = []string{"id-token:", "environment:", "ci-aws-credentials", "ci-assume-denied", "aws-actions/"}

func gateFile(env string) string { return "deploy-gate-" + env + ".yaml" }

// placeholderGate は、env のデプロイブランチへ入る Pull Request の workflow を、root がまだ無い間の形にします。plan の context を報告する
// job は、必ず失敗する1つの step だけにし（required-check-lint が形を見る）、AWS の認証を持つ job は外します。出所の検査は変えません。
func placeholderGate(src, env string) (string, error) {
	gone := []string{"detect-infra-code"}

	for _, root := range gateRoots {
		var err error
		if src, err = placeholderJob(src, env, root); err != nil {
			return "", err
		}

		gone = append(gone, "run-plan-"+env+"-"+root)
	}

	out, err := dropJobs(src, gone)
	if err != nil {
		return "", err
	}

	for _, mark := range credentialMarks {
		if strings.Contains(out, mark) {
			return "", xerrors.Wrapf(errShape, "%s の仮の形に、認証の %s が残っています", gateFile(env), mark)
		}
	}

	return out, nil
}

// placeholderJob は、env の root の plan の判定の job を、必ず失敗する形に替えます。
func placeholderJob(src, env, root string) (string, error) {
	head := "\n  plan-" + env + "-" + root + ":\n"

	before, rest, ok := strings.Cut(src, head)
	if !ok || strings.Contains(rest, head) {
		return "", xerrors.Wrapf(errShape, "%s の job plan-%s-%s がちょうど1つではありません", gateFile(env), env, root)
	}

	job, after := cutJob(rest)

	job, err := replaceOnce(job, "    needs: [run-plan-"+env+"-"+root+"]\n    if: ${{ always() }}\n", "")
	if err != nil {
		return "", err
	}

	if job, err = replaceOnce(job, "    permissions:\n      contents: read\n", "    permissions:\n      contents: none\n"); err != nil {
		return "", err
	}

	// 残すのは、egress の生成した step だけ。
	harden, _, ok := strings.Cut(job, "      - name: Checkout\n")
	if !ok {
		return "", xerrors.Wrapf(errShape, "%s の job plan-%s-%s に Checkout の step がありません", gateFile(env), env, root)
	}

	report := fmt.Sprintf("      - name: Report that the root does not exist yet\n        run: |\n          echo \"❌ env %s の %s root がまだありません\"\n          exit 1\n", env, root)
	if after != "" {
		report += "\n"
	}

	return before + head + harden + report + after, nil
}

// cutJob は、job の中身から始まる src を、その job の終わりと、次の job（直前のコメントを含む）からに分けます。
func cutJob(src string) (string, string) {
	at := 0

	for line := range strings.SplitAfterSeq(src, "\n") {
		if len(line) > 2 && line[:2] == "  " && line[2] != ' ' {
			return src[:at], src[at:]
		}

		at += len(line)
	}

	return src, ""
}

// placeGateEgress は、仮の形の workflow の job の行を egress の宣言へ戻します。必ず失敗する job は何も取らないので、クラスを持ちません。
func placeGateEgress(src, complete, env string) (string, error) {
	source := gateFile(env) + ":deploy-source-check-" + env
	names := append(make([]string, 0, 1+len(gateRoots)), source)

	for _, root := range gateRoots {
		names = append(names, gateFile(env)+":plan-"+env+"-"+root)
	}

	return placeJobParts(src, complete, names, func(p *part) error {
		if p.name == source {
			return nil
		}

		return p.setList("classes", nil)
	})
}

// placeJobParts は、完成の木の egress の宣言から、names の job の表を edit に掛けて差し込みます。位置は、完成の木での並びで直前に在り、src にも
// 在る job の後です。
func placeJobParts(src, complete string, names []string, edit func(*part) error) (string, error) {
	for _, s := range []string{src, complete} {
		if err := checkSections(s); err != nil {
			return "", err
		}
	}

	head, parts := splitParts(src)
	_, from := splitParts(complete)

	for _, name := range names {
		if jobPart(parts, name) >= 0 {
			return "", xerrors.Wrapf(errShape, "egress の宣言に job %s の表が既に在ります", name)
		}

		i := jobPart(from, name)
		if i < 0 {
			return "", xerrors.Wrapf(errShape, "完成の木の egress の宣言に job %s の表がありません", name)
		}

		at := lastBefore(parts, from[:i], "job")
		if at < 0 {
			return "", xerrors.Wrapf(errShape, "job %s の表を差し込む位置が決まりません", name)
		}

		p := from[i]
		p.body = slices.Clone(p.body)

		if err := edit(&p); err != nil {
			return "", err
		}

		parts = slices.Insert(parts, at+1, p)
	}

	out := joinParts(head, parts)

	kept := slices.DeleteFunc(parts, func(p part) bool { return p.kind == "job" && slices.Contains(names, p.name) })
	if joinParts(head, kept) != src {
		return "", xerrors.Wrap(errShape, "差し込んだ job の表を外しても、元の egress の宣言に戻りません")
	}

	return out, nil
}

func jobPart(parts []part, name string) int {
	return partIndex(parts, "job", name)
}

func partIndex(parts []part, kind, name string) int {
	return slices.IndexFunc(parts, func(p part) bool { return p.kind == kind && p.name == name })
}

// lastBefore は、before の kind の表のうち、parts にも在る最後のものの、parts での位置です。無ければ負。
func lastBefore(parts, before []part, kind string) int {
	for _, b := range slices.Backward(before) {
		if b.kind != kind {
			continue
		}

		if i := partIndex(parts, kind, b.name); i >= 0 {
			return i
		}
	}

	return -1
}

func joinParts(head []string, parts []part) string {
	out := slices.Clone(head)
	for _, p := range parts {
		out = append(append(out, p.lead...), p.body...)
	}

	return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
}
