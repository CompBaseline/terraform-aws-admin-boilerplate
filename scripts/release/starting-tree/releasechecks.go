package main

import (
	"fmt"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

const (
	releaseChecksFile = ".github/settings/release-checks.json"

	calledUsecases   = "usecases"
	excludedUsecases = "excluded_usecases"
	excludedPackages = "excluded_packages"
)

// excludeUsecase は、必須の検査の宣言 src の、どの env もまだ呼ばない usecase name と、name だけが持つ package を、対象外へ移します。
func excludeUsecase(src, name string) (string, error) {
	owned, err := ownedPackages(src, name)
	if err != nil {
		return "", err
	}

	if src, err = dropKeys(src, []string{name}, calledUsecases); err != nil {
		return "", err
	}

	if src, err = addItems(src, []string{fmt.Sprintf("%q: %q", name, "すべての環境を足した後に置く usecase。まだどの環境も呼ばない")}, excludedUsecases); err != nil {
		return "", err
	}

	rows := make([]string, 0, len(owned))
	for _, p := range owned {
		rows = append(rows, fmt.Sprintf("%q: %q", p, "まだどの環境も呼ばない usecase（"+name+"）の package"))
	}

	return addItems(src, rows, excludedPackages)
}

// includeUsecase は、excludeUsecase が対象外へ移した name を、完成の木の宣言 complete の字面のまま対象へ戻します。
func includeUsecase(src, complete, name string) (string, error) {
	owned, err := ownedPackages(complete, name)
	if err != nil {
		return "", err
	}

	if src, err = dropKeys(src, []string{name}, excludedUsecases); err != nil {
		return "", err
	}

	if src, err = dropKeys(src, owned, excludedPackages); err != nil {
		return "", err
	}

	from, _, err := children(complete, calledUsecases)
	if err != nil {
		return "", err
	}

	at := slices.IndexFunc(from, func(k span) bool { return k.key == name })
	row := indentOf(complete, from[at]) + complete[from[at].start:from[at].end]

	kids, _, err := children(src, calledUsecases)
	if err != nil {
		return "", err
	}

	if len(kids) == 0 {
		return "", xerrors.Wrapf(errShape, "%s の %s に行がありません", releaseChecksFile, calledUsecases)
	}

	for _, b := range slices.Backward(from[:at]) {
		if i := slices.IndexFunc(kids, func(k span) bool { return k.key == b.key }); i >= 0 {
			return src[:kids[i].end] + "," + row + src[kids[i].end:], nil
		}
	}

	open := strings.LastIndexAny(src[:kids[0].start], "[{") + 1

	return src[:open] + row + "," + src[open:], nil
}

// ownedPackages は、対象の usecase のうち name だけが持つ package です。name が対象に無いか、1つも無ければ errShape。
func ownedPackages(src, name string) ([]string, error) {
	kids, _, err := children(src, calledUsecases)
	if err != nil {
		return nil, err
	}

	var mine, others []string

	for _, k := range kids {
		rows, _, err := children(src, calledUsecases, k.key, "packages")
		if err != nil {
			return nil, err
		}

		for _, r := range rows {
			if p := src[r.value+1 : r.end-1]; k.key == name {
				mine = append(mine, p)
			} else {
				others = append(others, p)
			}
		}
	}

	mine = slices.DeleteFunc(mine, func(p string) bool { return slices.Contains(others, p) })
	if len(mine) == 0 {
		return nil, xerrors.Wrapf(errShape, "%s の %s に、%s だけの package がありません", releaseChecksFile, calledUsecases, name)
	}

	return mine, nil
}

// dropKeys は、path の指す object から keys を外します。1つでも無ければ errShape。
func dropKeys(src string, keys []string, path ...string) (string, error) {
	out, n, err := dropChildren(src, func(k, _ string) (bool, error) { return slices.Contains(keys, k), nil }, path...)
	if err != nil {
		return "", err
	}

	if n != len(keys) {
		return "", xerrors.Wrapf(errShape, "%s の %v に、%v がそろっていません", releaseChecksFile, path, keys)
	}

	return out, nil
}

// callsUsecase は、宣言 src が、usecase name を対象に持つかを返します。
func callsUsecase(src, name string) (bool, error) {
	kids, _, err := children(src, calledUsecases)

	return slices.ContainsFunc(kids, func(k span) bool { return k.key == name }), err
}
