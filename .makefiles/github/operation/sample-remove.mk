## サンプルと費用の掛かる道具の除去と、文書の言語の選択（scripts/release/sample-remove）
##
## 何をどの区分とし、どう印を置くかは scripts/README.md の sample-remove 行が持つ。

.PHONY: sample-remove-check ## 取り除く区分の印と manifest を検査（書き換えなし・CI 用）
sample-remove-check:
	@$(call RUN_SCRIPT,release/sample-remove,check)

.PHONY: sample-remove-paths-apply ## 取り除いた後の木で線の検証の検査を走らせる検査（removed-tree-verify）の paths を、manifest と印から導いて checks.json へ書く
sample-remove-paths-apply:
	@$(call RUN_SCRIPT,release/sample-remove,paths-apply)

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

# 選んだ結果は、作り直した生成物まで含めて1つの commit に積む（push はしない）。道具は作業ツリーに変更が在れば始めないので、
# 積まれるのは道具と作り直しが変えたものだけである。commit は hook を通すので、make を打った側（host）で行う。
.PHONY: setup-remove-doc-language ## 文書を LANG_CHOICE=en（英語だけ）・ja（日本語だけ）・both（両方）のどれかに決め、生成物を作り直して、結果を1つ commit する。DRY_RUN=1 で計画だけを表示
setup-remove-doc-language:
	@$(call RUN_SCRIPT,release/sample-remove,apply --class=language --lang=$(LANG_CHOICE)$(if $(DRY_RUN), --dry-run,))
	@$(if $(DRY_RUN),,{ { [ ! -d scripts/release/sample-remove ] || $(MAKE) --no-print-directory sample-remove-paths-apply; } && $(MAKE) --no-print-directory check-triggers-apply check-callers-apply egress-apply makefiles-readme-apply agent-rules-apply && git add -u && { git diff --cached --quiet || git commit -q -m "Docs: 文書の言語を LANG_CHOICE=$(LANG_CHOICE) に決める"; } && test -z "$$(git status --porcelain)"; } || { git status --short; echo "❌ 結果を commit できませんでした。変更は作業ツリーに残っています（戻し方は .makefiles/README.md の setup-remove-doc-language）" >&2; exit 1; })

.PHONY: setup-remove-all ## 残っている区分（サンプル、費用の掛かる道具、文書の言語）をすべて取り除き、取り除く道具も消して、生成物を作り直す。commit はしない。言語を選んでいなければ LANG_CHOICE=en・ja・both が要る。DRY_RUN=1 で計画だけを表示
setup-remove-all:
	@$(call RUN_SCRIPT,release/sample-remove,apply$(if $(LANG_CHOICE), --lang=$(LANG_CHOICE),)$(if $(DRY_RUN), --dry-run,))
	@$(if $(DRY_RUN),,{ [ ! -d scripts/release/sample-remove ] || $(MAKE) --no-print-directory sample-remove-paths-apply; } && $(MAKE) --no-print-directory check-triggers-apply check-callers-apply egress-apply makefiles-readme-apply agent-rules-apply)
