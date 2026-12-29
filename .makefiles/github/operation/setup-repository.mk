## リポジトリの初期化
.PHONY: setup-repo ## リポジトリの初期化

# git / gh の手順は scripts/repo/repo-setup が持つ（なぜシェルに置かないかは scripts/README.md の repo-setup 行）。ここは段の順と、
# 段の間で渡す値だけを持つ（ADR-0702 決定24）。前の段の結果が要る段は、始めに自分でそれを読んで確かめる。
# ホストの認証情報を使うため、ツールランナーは経由しない。
# host(repo/repo-setup): github — ホストの gh の認証でリポジトリを設定する
REPO_SETUP = $(call RUN_SCRIPT_HOST,repo/repo-setup,$(1))
# 宛先は、gh の解決の設定に頼らず、origin の指す先を段ごとに渡す。読めなければ空になり、受け取った段が落ちる。
SETUP_TARGET = REPO_SETTINGS_REPO="$$($(call REPO_SETUP,target))"
# host(repo/repo-settings): github — GitHub の API で保護設定と run を読む
SETUP_CHECK = $(call RUN_SCRIPT_HOST_GITHUB_ARGS,repo/repo-settings) $(1) -repo "$$($(call REPO_SETUP,target))"

# 並びの理由:
#   - 始められる状態かの確かめは、最初の書き込みの前に終える。
#   - environment は、workflow を有効にする前に置く。無い environment を使う workflow が走ると、GitHub が保護の無いものを作る。
#   - 線の ruleset は、線の検証の run が在ることを確かめてから当てる。先に当てると、run を起こす push ができなくなる。
#   - 初期タグは済んだ印なので、打ち直しの要る段より後に打つ。Private Vulnerability Reporting だけは、リポジトリの種類で使えないことが
#     在るので、その後に置く。
setup-repo:
	@$(call REPO_SETUP,preflight)

	@echo "🔧 ghコマンドのログインを開始します..."
	@$(MAKE) setup-gh-login
	@echo "✅ ghコマンドのログインが完了しました。"

	@$(call REPO_SETUP,ready)
	@$(call SETUP_CHECK,setup-ready)

	@$(call REPO_SETUP,bootstrap)

	@echo "🔧 environment の適用を開始します..."
	@$(MAKE) setup-environments-apply $(SETUP_TARGET)
	@echo "✅ environment の適用を終了します。"

	@echo "🔧 ワークフローの有効化を開始します..."
	@$(MAKE) setup-workflows-enable $(SETUP_TARGET)
	@echo "✅ ワークフローの有効化を終了します。"

	@$(call REPO_SETUP,release-notes)
	@$(call SETUP_CHECK,line-run-started)

	@echo "🔧 ルールセットの適用を開始します..."
	@$(MAKE) setup-branch-protection-apply $(SETUP_TARGET)
	@echo "✅ ルールセットの適用を終了します。"

	@echo "🔧 ラベルの初期化を開始します..."
	@$(MAKE) setup-labels-delete-all $(SETUP_TARGET)
	@$(MAKE) setup-labels-create $(SETUP_TARGET)
	@echo "✅ ラベルの初期化を終了します。"

	@$(call REPO_SETUP,detach-upstream)
	@$(call SETUP_CHECK,setup-settled)
	@$(call REPO_SETUP,reset-tags)

	@echo "🔧 Private Vulnerability Reporting の適用を開始します..."
	@$(MAKE) setup-vulnerability-reporting-apply $(SETUP_TARGET) || { echo "❌ Private Vulnerability Reporting を適用できませんでした。ほかの初期化は済んでいます。直したら make setup-vulnerability-reporting-apply で適用し直してください。"; exit 1; }
	@echo "✅ Private Vulnerability Reporting の適用を終了します。"

	@echo "✅ 初期化が完了しました。デプロイブランチと、その ruleset はまだ在りません。続きは docs/setup/bootstrap.md です"
