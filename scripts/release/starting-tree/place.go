package main

import (
	"encoding/json"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

const (
	releaseBaseKey = "release_base"
	afterKey       = "after"
)

// predecessors は、本番の env への昇格の先行になる env です。
var predecessors = []string{"dev", "stg"}

// placeRows は、完成の木の行を差し込み、その行を外すと元の src に字面まで戻ることを確かめます。
func placeRows(src, complete, field string, values []string, path ...string) (string, error) {
	out, err := insertByField(src, complete, field, values, path...)
	if err != nil {
		return "", err
	}

	return out, undone(src, out, field, values, path...)
}

// undone は、after から values の行を外したものが before と同じでなければ errShape です。
func undone(before, after, field string, values []string, path ...string) error {
	got, err := dropByField(after, field, values, path...)
	if err != nil {
		return err
	}

	if got != before {
		return xerrors.Wrapf(errShape, "差し込んだ行（%s が %s）を外しても、元の宣言に戻りません", field, strings.Join(values, ", "))
	}

	return nil
}

// placeBranch は、env のデプロイブランチの行を、立ち上げ中の印を付けて戻します。完成の木で本番がリリースの基点なら、
// 管理アカウントの行からその印を移します。
func placeBranch(src, complete, env string) (string, error) {
	out, err := placeRows(src, complete, "env", []string{env}, "deploy")
	if err != nil {
		return "", err
	}

	movesBase := false
	if out, err = editRow(out, "env", env, func(row string) (string, error) {
		if err := baseKeys(row, env); err != nil {
			return "", err
		}

		movesBase = strings.Contains(row, `"release_base"`)
		return appendMember(row, `"`+bringingUpKey+`": true`)
	}, "deploy"); err != nil {
		return "", err
	}

	if env != promotionEnv {
		return out, nil
	}

	if err := checkAfter(out); err != nil {
		return "", err
	}

	if !movesBase {
		return out, nil
	}
	return editRow(out, "env", managementEnv, dropBase, "deploy")
}

// baseKeys は、本番だけが先行を持ち、メンバーでは本番だけがリリースの基点になれることを確かめます。
func baseKeys(row, env string) error {
	kids, _, err := children(row)
	if err != nil {
		return err
	}
	hasAfter := slices.ContainsFunc(kids, func(k span) bool { return k.key == afterKey })
	hasBase := slices.ContainsFunc(kids, func(k span) bool { return k.key == releaseBaseKey })
	if hasAfter != (env == promotionEnv) || (hasBase && env != promotionEnv) {
		return xerrors.Wrapf(errShape, "完成の木の %s の行の %s または %s が想定と違います", env, afterKey, releaseBaseKey)
	}
	return nil
}

// dropBase は、ブランチの行 row から、起点の印をちょうど1つ外します。
func dropBase(row string) (string, error) {
	out, n, err := dropChildren(row, func(key, _ string) (bool, error) { return key == releaseBaseKey, nil })
	if err != nil {
		return "", err
	}

	if n != 1 {
		return "", xerrors.Wrapf(errShape, "%s の行の %s が %d 個です", managementEnv, releaseBaseKey, n)
	}

	return out, nil
}

// checkAfter は、本番の行の先行のブランチが、先行の env のいまの行のブランチと同じ組であることを確かめます。
func checkAfter(src string) error {
	var decl struct {
		Deploy []struct {
			Branch string   `json:"branch"`
			Env    string   `json:"env"`
			After  []string `json:"after"`
		} `json:"deploy"`
	}
	if err := json.Unmarshal([]byte(src), &decl); err != nil {
		return xerrors.Join(errShape, err)
	}

	var after, want []string

	for _, d := range decl.Deploy {
		if d.Env == promotionEnv {
			after = d.After
		}

		if slices.Contains(predecessors, d.Env) {
			want = append(want, d.Branch)
		}
	}

	slices.Sort(after)
	slices.Sort(want)

	if len(want) != len(predecessors) || !slices.Equal(after, want) {
		return xerrors.Wrapf(errShape, "%s の %s が %s で、いまの %s のブランチ（%s）と違います",
			promotionEnv, afterKey, strings.Join(after, ", "), strings.Join(predecessors, "・"), strings.Join(want, ", "))
	}

	return nil
}

// placeEnvironments は、env の environment の行を戻し、env を立ち上げ中として名指します。
func placeEnvironments(src, complete, env string) (string, error) {
	out, err := placeRows(src, complete, "name", environmentNames([]string{env}))
	if err != nil {
		return "", err
	}

	return nameBringingUp(out, env)
}

// editRow は、path の指す array か object の行のうち、field の値が id であるちょうど1つを f で書き換えます。
func editRow(src, field, id string, f func(string) (string, error), path ...string) (string, error) {
	rows, _, err := children(src, path...)
	if err != nil {
		return "", err
	}

	ids, err := rowIDs(src, field, rows)
	if err != nil {
		return "", err
	}

	if n := count(ids, id); n != 1 {
		return "", xerrors.Wrapf(errShape, "%s が %s の行が %d 個です", field, id, n)
	}

	r := rows[slices.Index(ids, id)]

	row, err := f(src[r.value:r.end])
	if err != nil {
		return "", err
	}

	return src[:r.value] + row + src[r.end:], nil
}
