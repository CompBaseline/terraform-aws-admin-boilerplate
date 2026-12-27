## サンプルと費用の掛かる道具の除去と、文書の言語の選択（scripts/release/sample-remove）
##
## 何をどの区分とし、どう印を置くかは scripts/README.md の sample-remove 行が持つ。

.PHONY: sample-remove-check ## 取り除く区分の印と manifest を検査（書き換えなし・CI 用）
sample-remove-check:
	@$(call RUN_SCRIPT,release/sample-remove,check)

.PHONY: sample-remove-paths-apply ## 取り除いた後の木で線の検証の検査を走らせる検査（removed-tree-verify・removed-tree-rest）の paths を、manifest と印から導いて checks.json へ書く
sample-remove-paths-apply:
	@$(call RUN_SCRIPT,release/sample-remove,paths-apply)

.PHONY: sample-remove-remaining ## [CI] 残っているサンプルと費用の掛かる道具のパスと、一方だけを取り除いて確かめる区分を、GITHUB_OUTPUT の行の形で出す
sample-remove-remaining:
	@$(call RUN_SCRIPT,release/sample-remove,remaining)

# 以下の取り除きの入口は、取り除いた後に、印を持てない生成物を作り直す。子の make は取り除いた後の木を読み直す。
# 取り除く道具が残る（区分が残っている）木では、取り除いた後の木の検査の paths も導き直す。作り直しが落ちたら、取り除いた
# 後の木で make check-triggers-apply check-callers-apply egress-apply makefiles-readme-apply agent-rules-apply を打ち直し、道具が残る木では
# 先に make sample-remove-paths-apply も打つ。
.PHONY: setup-remove-samples ## サンプルを取り除き、生成物を作り直す。commit はしない。DRY_RUN=1 で計画だけを表示
setup-remove-samples:
	@$(call RUN_SCRIPT,release/sample-remove,apply --class=sample$(if $(DRY_RUN), --dry-run,))
	@$(if $(DRY_RUN),,{ [ ! -d scripts/release/sample-remove ] || $(MAKE) --no-print-directory sample-remove-paths-apply; } && $(MAKE) --no-print-directory check-triggers-apply check-callers-apply egress-apply makefiles-readme-apply agent-rules-apply)

.PHONY: setup-remove-licensed ## private で費用が掛かる道具を取り除き、生成物を作り直す。commit はしない。ONLY=sonarcloud か ONLY=github-code-security で絞る。DRY_RUN=1 で計画だけを表示
setup-remove-licensed:
	@$(call RUN_SCRIPT,release/sample-remove,apply --class=licensed$(if $(ONLY), --only=$(ONLY),)$(if $(DRY_RUN), --dry-run,))
	@$(if $(DRY_RUN),,{ [ ! -d scripts/release/sample-remove ] || $(MAKE) --no-print-directory sample-remove-paths-apply; } && $(MAKE) --no-print-directory check-triggers-apply check-callers-apply egress-apply makefiles-readme-apply agent-rules-apply)

# doc-language:begin
# 道具と commit の件名へ渡す LANG_CHOICE。引数とシェルの字を紛れ込ませないため、1語の en・ja・both のほかは invalid にして、
# 道具に断らせる。
DOC_LANG = $(if $(filter-out en ja both,$(LANG_CHOICE))$(word 2,$(LANG_CHOICE)),invalid,$(strip $(LANG_CHOICE)))
# 説明の節は途中で消えるので、戻し方は案内の文が持つ。
DOC_LANG_FAILED = { git status --short; echo "❌ 言語の選択を最後まで終えられませんでした。git log -1 がこの選択の commit でなければ、git reset --hard HEAD と git clean -fd で始める前の木に戻ります" >&2; exit 1; }

# 選んだ結果は、作り直した生成物まで含めて1つの commit に積む（push はしない）。道具は作業ツリーに変更が在れば始めないので、
# 積まれるのは道具と作り直しが変えたものだけである（走っている間に木を触らない）。commit は hook を通すので、make を打った側
# （host）で行う。言語は1度だけ選ぶので、選ぶとこの入口も同じ commit の中で消える（make は読み終えた宣言で最後の行まで走る）。生成物の区間が欠けていると書き換えた後の作り直しで落ちるので、先に検査で確かめる。commit の行は、$(MAKE) を含む
# 行と分ける —— 含む行は make -n でも走る。
.PHONY: setup-remove-doc-language ## 文書を LANG_CHOICE=en（英語だけ）・ja（日本語だけ）・both（両方）のどれかに決め、生成物を作り直して、結果を1つ commit する。DRY_RUN=1 で計画だけを表示
setup-remove-doc-language:
	@$(if $(filter en ja both,$(DOC_LANG)),$(MAKE) --no-print-directory sample-remove-check check-triggers-check egress-check makefiles-readme-check agent-rules-check)
	@$(call RUN_SCRIPT,release/sample-remove,apply --class=language --lang=$(DOC_LANG)$(if $(DRY_RUN), --dry-run,))
	@$(if $(DRY_RUN),,{ { [ ! -d scripts/release/sample-remove ] || $(MAKE) --no-print-directory sample-remove-paths-apply; } && $(MAKE) --no-print-directory check-triggers-apply check-callers-apply egress-apply makefiles-readme-apply agent-rules-apply; } || $(DOC_LANG_FAILED))
	@$(if $(DRY_RUN),,{ git add -u && { git diff --cached --quiet; rc=$$?; if [ "$$rc" = 1 ]; then git commit -q -m "Docs: 文書の言語を LANG_CHOICE=$(DOC_LANG) に決める"; else [ "$$rc" = 0 ]; fi; } && left=$$(git status --porcelain --untracked-files=all) && [ -z "$$left" ]; } || $(DOC_LANG_FAILED))

# doc-language:end
# doc-language:replace-begin
.PHONY: setup-remove-all ## 残っている区分（サンプル、費用の掛かる道具、文書の言語）をすべて取り除き、取り除く道具も消して、生成物を作り直す。commit はしない。言語を選んでいなければ LANG_CHOICE=en・ja・both が要る。DRY_RUN=1 で計画だけを表示
setup-remove-all:
	@$(call RUN_SCRIPT,release/sample-remove,apply$(if $(DOC_LANG), --lang=$(DOC_LANG),)$(if $(DRY_RUN), --dry-run,))
# doc-language:replace-with
# = .PHONY: setup-remove-all ## 残っている区分（サンプル、費用の掛かる道具）をすべて取り除き、取り除く道具も消して、生成物を作り直す。commit はしない。DRY_RUN=1 で計画だけを表示
# = setup-remove-all:
# = 	@$(call RUN_SCRIPT,release/sample-remove,apply$(if $(DRY_RUN), --dry-run,))
# doc-language:replace-end
	@$(if $(DRY_RUN),,{ [ ! -d scripts/release/sample-remove ] || $(MAKE) --no-print-directory sample-remove-paths-apply; } && $(MAKE) --no-print-directory check-triggers-apply check-callers-apply egress-apply makefiles-readme-apply agent-rules-apply)
