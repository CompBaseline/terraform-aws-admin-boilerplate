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
const firstEnv = "log-archive"

var errRows = xerrors.New("❌ 段の木の検査の行を決められません")

// row は、starting-tree.yaml の member-declarations と member-policy が作る木の1つです。Keep は、先に置き終えた env をコンマで並べたもの。
type row struct {
	Stage int    `json:"stage"`
	Env   string `json:"env"`
	Keep  string `json:"keep"`
}

func (r row) String() string { return fmt.Sprintf("段%d の %s", r.Stage, r.Env) }

// pushEnvs は、push のたびに見る env です。置く順の最初と最後で、残りの env の木はこの2つの間に在ります。
var pushEnvs = []string{firstEnv, "prd"}

// allRows は、段の木の検査のすべての行です。
func allRows() []row {
	return []row{
		{1, firstEnv, ""},
		{1, "prd", firstEnv + ",dev,stg"},
		{2, firstEnv, ""},
		{2, "security", firstEnv},
		{2, "dev", firstEnv},
		{2, "stg", firstEnv + ",dev"},
		{2, "prd", firstEnv + ",dev,stg"},
		{3, firstEnv, ""},
		{3, "security", firstEnv},
		{3, "dev", firstEnv},
		{3, "stg", firstEnv + ",dev"},
		// 5つの env が揃う木は、この行だけが作る。
		{3, "prd", firstEnv + ",security,dev,stg"},
	}
}

// selectRows は、all のうち起動の種類 event で走る行と、走らない行を返します。pull_request で走るのは、一番後の段の pushEnvs だけです。
// pushEnvs の行がちょうど1つずつ無ければ errRows です。行の無い matrix の job は、何も見ずに終わります。
func selectRows(all []row, event string) (run, skipped []row, err error) {
	last := 0
	for _, r := range all {
		last = max(last, r.Stage)
	}

	var found []string

	for _, r := range all {
		pushed := r.Stage == last && slices.Contains(pushEnvs, r.Env)
		if pushed {
			found = append(found, r.Env)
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

	if !slices.Equal(slices.Sorted(slices.Values(found)), pushEnvs) {
		return nil, nil, xerrors.Wrapf(errRows, "段%d の行が %v です（要るのは %v を1つずつ）", last, found, pushEnvs)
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
