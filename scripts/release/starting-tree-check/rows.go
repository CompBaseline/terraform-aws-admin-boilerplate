package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

// firstEnv は、最初に置く env です。後の env の木には、いつも先に在ります。
const firstEnv = logArchive

var errRows = xerrors.New("❌ 段の木の検査の行を決められません")

// row は、starting-tree.yaml の member-declarations と member-policy が作る木の1つです。どの行も、Env の段1 から Stage までを作り、最後の木を検査します。
type row struct {
	Stage int    `json:"stage"`
	Env   string `json:"env"`
	// Keep は、先に置き終えた env をコンマで並べたもの。
	Keep string `json:"keep"`
	// Wire は、段1 の前に要る監査の段。
	Wire string `json:"wire"`
	// Light の行には、Go のテストと Policy を掛けない。
	Light bool `json:"light"`
	// Ledger の行は、Stage の後に、運用の台帳を置く監査の段までを作る。
	Ledger bool `json:"ledger"`
}

func (r row) String() string {
	name := fmt.Sprintf("段%d の %s", r.Stage, r.Env)
	if r.Ledger {
		name += "（台帳）"
	}

	return name
}

// pushEnvs は、Pull Request で見る env です。置く順の最初と最後で、残りの env の木はこの2つの間に在ります。
var pushEnvs = []string{firstEnv, "prd"}

// pushStages は、Pull Request で見る段の数です。後ろから数えます。段4 の木だけが、一時の module を手放す許可を持ちます。
const pushStages = 2

func allRows() []row {
	const (
		security = firstEnv + ",security"
		all      = security + ",dev,stg"
	)

	return []row{
		{1, firstEnv, "", "", false, false},
		{2, firstEnv, "", "", false, false},
		{3, firstEnv, "", "", false, false},
		{4, firstEnv, "", "", false, false},
		{5, firstEnv, "", "", false, false},
		// 監査の段 config の後の木に Policy を掛けるのは、この行だけ。
		{1, "security", firstEnv, "config", false, false},
		{5, "security", firstEnv, "config", true, false},
		{2, "dev", security, "reader", false, false},
		{3, "dev", security, "reader", false, false},
		{4, "dev", security, "reader", false, false},
		{5, "dev", security, "reader", false, false},
		{5, "stg", security + ",dev", "", true, false},
		{1, "prd", all, "", false, false},
		{2, "prd", all, "", false, false},
		// 5つの env の root が揃い、pending_envs が残る木は、この行だけが作る。
		{3, "prd", all, "", false, false},
		{4, "prd", all, "", false, false},
		{5, "prd", all, "", false, false},
		// この行は手で起動したときだけ走る。鍵を引いた後の木と完成の木の一致は、Pull Request でも、台帳でない段5 の prd の行が見る。
		{5, "prd", all, "", false, true},
	}
}

// selectRows は、all のうち起動の種類 event で走る行と、走らない行を返します。pull_request で走るのは、後ろの pushStages 個の段の pushEnvs だけです。
// その行がちょうど1つずつ無ければ errRows です。行の無い matrix の job は、何も見ずに終わります。
func selectRows(all []row, event string) (run, skipped []row, err error) {
	last := 0
	for _, r := range all {
		last = max(last, r.Stage)
	}

	want := make([]string, 0, pushStages*len(pushEnvs))

	var found []string

	for _, env := range pushEnvs {
		for i := range pushStages {
			want = append(want, row{Stage: last - i, Env: env}.String())
		}
	}

	for _, r := range all {
		pushed := slices.Contains(want, r.String())
		if pushed {
			found = append(found, r.String())
		}

		if pushed || event == "workflow_dispatch" {
			run = append(run, r)
		} else {
			skipped = append(skipped, r)
		}
	}

	if event != "pull_request" && event != "workflow_dispatch" {
		return nil, nil, xerrors.Wrapf(errRows, "起動の種類 %q を知りません", event)
	}

	if !slices.Equal(slices.Sorted(slices.Values(found)), slices.Sorted(slices.Values(want))) {
		return nil, nil, xerrors.Wrapf(errRows, "push のたびに見る行が %v です（要るのは %v を1つずつ）", found, want)
	}

	return run, skipped, nil
}

// runRows は、event で走る行の JSON と、走らない行の名前を、GITHUB_OUTPUT の行の形で出します。
func runRows(event string, w io.Writer) error {
	run, skipped, err := selectRows(allRows(), event)
	if err != nil {
		return err
	}

	body, err := json.Marshal(run)
	if err != nil {
		return xerrors.Join(errRows, err)
	}

	names := make([]string, 0, len(skipped))
	for _, r := range skipped {
		names = append(names, r.String())
	}

	if _, err := fmt.Fprintf(w, "rows=%s\nskipped=%s\n", body, strings.Join(names, "、")); err != nil {
		return xerrors.Join(errRows, err)
	}

	return nil
}
