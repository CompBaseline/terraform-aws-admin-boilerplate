## リポジトリの初期化
.PHONY: setup-repo ## リポジトリの初期化

# 手順と順は scripts/repo/repo-setup が持つ（理由は scripts/README.md の repo-setup 行）。ここは、gh の login と、GitHub を読む確かめの
# 起動の形だけを渡す。ホストの認証情報を使うため、ツールランナーは経由しない。
# host(repo/repo-setup): github — ホストの gh の認証でリポジトリを設定する
# host(repo/repo-settings): github — GitHub の API で保護設定と run を読む
setup-repo:
	@$(call RUN_SCRIPT_HOST,repo/repo-setup,preflight)

	@echo "🔧 ghコマンドのログインを開始します..."
	@$(MAKE) setup-gh-login
	@echo "✅ ghコマンドのログインが完了しました。"

	@$(call RUN_SCRIPT_HOST_ARGS,repo/repo-setup) initialize $(call RUN_SCRIPT_HOST_GITHUB_ARGS,repo/repo-settings)
