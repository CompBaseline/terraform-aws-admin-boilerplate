package main

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/checksdecl"
)

var (
	// pathToken は、展開した行の中の、path になりうる語です。
	pathToken = regexp.MustCompile(`[A-Za-z0-9_.@%+/-]+`)
	// toolBuild は、scripts の道具を build か run する行が名指す package です。
	toolBuild = regexp.MustCompile(`(?:^|[\s'"])\./([a-z0-9-]+/[a-z0-9-]+)(?:$|[^A-Za-z0-9_/-])`)
)

// lineInputs は、展開した行 lines が名指す、追跡しているファイル・ディレクトリと、go -C scripts が build する道具の package を、
// 入力の名前（ディレクトリは末尾に `/`）で、字の順に返します。known は [checksdecl.TrackedNames] の値。
func lineInputs(lines []string, known map[string]string) []string {
	out := map[string]bool{}
	for _, l := range lines {
		if strings.Contains(l, "go -C scripts ") {
			for _, m := range toolBuild.FindAllStringSubmatch(l, -1) {
				if n, ok := known["scripts/"+m[1]]; ok {
					out[n] = true
				}
			}
		}
		for _, w := range pathToken.FindAllString(l, -1) {
			if n, ok := known[path.Clean(w)]; ok {
				out[n] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(out))
}

// lineNames は、展開した行に名前が出ても、検査の入力ではないディレクトリと、その理由です。
var lineNames = map[string]string{
	"scripts/":  "go の作業ディレクトリ。道具の package と lib は、それぞれ別に求める",
	"conftest/": "Conftest の道具の名前。読む Policy は、下のディレクトリの名前で別に求める",
}

// rootNames は、TF_ROOTS の既定の値として展開に出る Terraform の木です。
var rootNames = []string{"env/", "modules/", "usecases/"}

// namesElsewhere は、検査 ck の展開に出る名前のうち、読むファイルを check-paths-lint が求めるものを返します。plan は env の root から
// 辿る usecase と module だけを、trivy-config は走査器が読む種類のファイルだけを、docker-lint は docker/*/Dockerfile だけを読む。
// versions-check の docker/ は、道具が探す md でないファイルである。
func namesElsewhere(ck checksdecl.Check) []string {
	switch {
	case ck.PlanEnv != "" || ck.Name == "trivy-config":
		return rootNames
	case ck.Name == "docker-lint" || ck.Name == "versions-check":
		return []string{"docker/"}
	}
	return nil
}

// uncoveredInputs は、names のうち、lineNames に無く、paths が覆わないものを返します。
func uncoveredInputs(paths, names []string) []string {
	var out []string
	for _, n := range names {
		if lineNames[n] == "" && !checksdecl.CoversInput(paths, n) {
			out = append(out, n)
		}
	}
	return out
}
