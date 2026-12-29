package main

import (
	"log"
	"slices"

	"scripts/lib/xerrors"
)

const upstream = "upstream"

var errReporting = xerrors.New("❌ Private Vulnerability Reporting を適用できませんでした。ほかの初期化は済んでいます。直したら make setup-vulnerability-reporting-apply で適用し直してください")

// stage は、初期化の1段。
type stage struct {
	name string
	do   func() error
}

// runInitialize は、初期化の段を順に打ち、落ちた段で止まります。check は、repo-settings を起動する前置き。
//
// 並びの理由:
//   - 確かめは、どれも最初の書き込みの前に終える。
//   - environment は、workflow を有効にする前に置く。無い environment を使う workflow が走ると、GitHub が保護の無いものを作る。
//   - 線の ruleset は、線の検証の run が在ることを確かめてから当てる。先に当てると、run を起こす push ができなくなる。
//   - 初期タグは済んだ印なので、打ち直しの要る段より後に打つ。Private Vulnerability Reporting だけは、リポジトリの種類で使えないことが
//     在るので、その後に置く。
func runInitialize(r runner, s setup, check []string) error {
	var repo string

	settings := func(sub string) func() error {
		return func() error {
			return r.run(step{name: check[0], args: append(slices.Clone(check[1:]), sub, "-repo", repo)})
		}
	}

	for _, st := range []stage{
		{"手元と origin の確かめ", func() error { return runReady(r, s) }},
		{"宛先の確かめ", func() (err error) {
			repo, err = resolveTarget(r)

			return err
		}},
		{"GitHub の確かめ", settings("setup-ready")},
		{"線の push とデフォルトブランチの移動", func() error { return runBootstrap(r, s) }},
		{"environment の適用", makeTarget(r, "setup-environments-apply")},
		{"workflow の有効化", makeTarget(r, "setup-workflows-enable")},
		{"リリースノートの初期化", func() error {
			if err := runPruneReleaseNotes(); err != nil {
				return err
			}

			return runCommitReleaseNotes(r, s)
		}},
		{"線の検証の run の確かめ", settings("line-run-started")},
		{"線の ruleset の適用", makeTarget(r, "setup-branch-protection-apply")},
		{"ラベルの初期化", makeTarget(r, "setup-labels-delete-all", "setup-labels-create")},
		{"upstream の取り外し", func() error { return removeUpstream(r) }},
		{"environment の突合", settings("setup-settled")},
		{"タグの初期化", func() error { return resetTags(r) }},
		{"Private Vulnerability Reporting の適用", func() error {
			if err := makeTarget(r, "setup-vulnerability-reporting-apply")(); err != nil {
				return xerrors.Join(errReporting, err)
			}

			return nil
		}},
	} {
		log.Printf("🔧 %s", st.name)

		if err := st.do(); err != nil {
			return xerrors.Wrap(err, st.name)
		}
	}

	log.Printf("✅ 初期化が完了しました。デプロイブランチと、その ruleset はまだ在りません。続きは docs/setup/bootstrap.md です")

	return nil
}

func makeTarget(r runner, targets ...string) func() error {
	return func() error {
		for _, target := range targets {
			if err := r.run(step{name: "make", args: []string{target}}); err != nil {
				return err
			}
		}

		return nil
	}
}

// removeUpstream は、remote upstream が在れば外します。
func removeUpstream(r runner) error {
	out, err := r.output("git", "remote")
	if err != nil {
		return err
	}

	if !slices.Contains(parseLines(out), upstream) {
		return nil
	}

	return r.run(step{name: "git", args: []string{"remote", "remove", upstream}})
}
