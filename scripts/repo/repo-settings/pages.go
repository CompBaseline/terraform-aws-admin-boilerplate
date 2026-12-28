package main

import (
	"slices"

	"scripts/lib/xerrors"
)

const (
	// pagesEnvironment は、構成図を GitHub Pages へ公開する environment の名前（ADR-0704）。
	pagesEnvironment = "github-pages"
	// deployFromReleaseBase は、release_base のデプロイブランチ1つだけを許す種類。pagesEnvironment だけが使う。
	deployFromReleaseBase = "release-base"
)

// validatePagesEnvironment は、pagesEnvironment と deployFromReleaseBase が必ず組であることを検証します。
func validatePagesEnvironment(e environment) error {
	if (e.Name == pagesEnvironment) != (e.DeployFrom == deployFromReleaseBase) {
		return xerrors.Wrapf(errDeclaration, "environment %q の deploy_from %q: %q と deploy_from %q は、互いだけと組にしてください", e.Name, e.DeployFrom, pagesEnvironment, deployFromReleaseBase)
	}
	return nil
}

// pagesPatterns は、deployFromReleaseBase の展開です。release_base のデプロイブランチが無ければ、何も許さない。
func pagesPatterns(b branches) []string {
	base, ok := b.ReleaseBase()
	if !ok {
		return []string{}
	}
	return []string{base.Branch}
}

// checkPagesEnvironments は、envs の pagesEnvironment の展開が [checkPagesPatterns] を満たすことを確かめます。
func checkPagesEnvironments(b branches, envs []environment) error {
	for _, e := range envs {
		if e.Name != pagesEnvironment {
			continue
		}
		if err := checkPagesPatterns(b, environmentPatterns(b, e)); err != nil {
			return err
		}
	}
	return nil
}

// checkPagesPatterns は、patterns が release_base のデプロイブランチの名前ちょうど1つであることを確かめます。
func checkPagesPatterns(b branches, patterns []string) error {
	var want []string
	for _, d := range b.Deploy {
		if d.ReleaseBase {
			want = append(want, d.Branch)
		}
	}
	if len(want) != 1 || !slices.Equal(patterns, want) {
		return xerrors.Wrapf(errDeclaration, "environment %q が許すブランチは release_base のデプロイブランチ %q ちょうど1つでなければなりません（展開: %q）", pagesEnvironment, want, patterns)
	}
	return nil
}
