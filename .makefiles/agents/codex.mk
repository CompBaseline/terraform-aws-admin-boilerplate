# Codex CLI と Claude Code の設定を支える入口。何をどこに置くかは .codex/README.md と .claude/README.md が持つ。

override CODEX_CHECK_WARN := go-lint go-test go-test-cover editorconfig-check md-lint tf-fmt-check tf-validate tf-lint tf-test tf-policy
override CODEX_MAKE_RULES := .codex/rules/make-targets.rules

.PHONY: .codex-make-always
codex-%: .codex-make-always
	@set -eu; \
	target='$(subst ','\'',$*)'; \
	found=; \
	if [ -r '$(CODEX_MAKE_RULES)' ]; then \
		while IFS= read -r line; do \
			case "$$line" in \
				"# codex-forbidden: $$target") printf 'codex: forbidden: make %s は Codex から実行できません。\n' "$$target" >&2; exit 2 ;; \
				'# codex-forbidden: '*) found=1 ;; \
			esac; \
		done < '$(CODEX_MAKE_RULES)'; \
	fi; \
	test -n "$$found" || { echo 'codex: 禁止一覧を読めません。make agent-rules-apply で生成してください。' >&2; exit 2; }; \
	$(if $(filter $(CODEX_CHECK_WARN),$*),printf 'codex: warn: make %s はユーザーの明示的な指示を受けてから実行してください。確認済みであれば問題ありません。\n' "$$target" >&2;,) \
	exec $(MAKE) --no-print-directory -- "$(AI_QUIET_PREFIX)$$target"

# Codex のログインはホストに在るので、ホストで走らせる。
.PHONY: sync-ai-handoff ## sync-ai の移植の契約を Codex へ非対話で渡し、対象の変更を報告する（CONTRACT=<tmp/skills/sync-ai/ の下の契約> TARGETS="<.codex/skills/<name> か .codex/agents/<file>> ..."、モデルは MODEL=、上限は TIMEOUT=<Go の期間>）
# host(agent/sync-ai): agent-cli — ホストにログインした Codex の CLI を起動する
sync-ai-handoff:
	@$(call RUN_SCRIPT_HOST_ARGS,agent/sync-ai) -contract "$(CONTRACT)"$(foreach t,$(TARGETS), -target "$(t)")$(if $(MODEL), -model "$(MODEL)")$(if $(TIMEOUT), -timeout "$(TIMEOUT)")

.PHONY: agent-rules-apply ## Codex の rules・make の禁止一覧・hook と Claude Code の設定を宣言から生成
agent-rules-apply:
	@$(call RUN_SCRIPT,agent/agent-rules,apply)

.PHONY: agent-rules-check ## Codex の rules・make の禁止一覧・hook と Claude Code の設定が宣言どおりか検証（読み取りのみ）
agent-rules-check:
	@$(call RUN_SCRIPT,agent/agent-rules,check)

# 1回目の build に binary の入力の hash を計算させ、その値を埋め込んで build し直す（agent-hook は起動のたびに今の source
# と照らす）。1回目と2回目の間は tmp/bin/agent-hook が hash を持たず、command-guard は古い binary として判定して知らせ、ほかの hook は判定せずに知らせる（.claude/README.md）。
# どこかで落ちたら、build の前の binary に戻し、前の binary が無ければ途中の binary を取り除く（hash を持たない binary を残さない）。
# build の間は印（.agent-hook.build.running）を置き、10分の内の印が在れば始めない。手で打つ build と、古い binary が起動する作り直し
# （agent-hook rebuild）が、同じ binary と .agent-hook.prev を書き合わないため。
.PHONY: agent-hook-build ## Claude Code と Codex の hook の binary（tmp/bin/agent-hook）を、入力の hash を埋め込んで build
# host(agent/agent-hook): agent-hook,make,host-state,git — Claude Code と Codex の hook（.claude/settings.json と .codex/hooks.json から scripts/agent/agent-hook/launch.sh）がホストで起動し、作業の窓の置き場を読み書きし、送出の make と binary の作り直しの make を起動し、セッションの開始で origin のリリースの線の ref を git fetch する
agent-hook-build:
	@set -eu; b="$(SCRIPT_BIN)/agent-hook"; p="$(SCRIPT_BIN)/.agent-hook.prev"; m="$(SCRIPT_BIN)/.agent-hook.build.running"; \
	if [ -n "$$(find "$$m" -mmin -10 2>/dev/null)" ]; then \
		echo "❌ agent-hook: 別の build が走っています（$${m}）。終わってから走らせてください" >&2; exit 1; \
	fi; \
	mkdir -p "$(SCRIPT_BIN)"; touch "$$m"; trap 'rm -f "$$m"' EXIT; \
	restore() { if [ -f "$$p" ]; then mv -f "$$p" "$$b"; else rm -f "$$b"; fi; }; \
	if [ -f "$$b" ]; then cp -p "$$b" "$$p.tmp"; mv -f "$$p.tmp" "$$p"; fi; \
	trap 'restore; exit 130' INT HUP TERM; \
	if ! { $(call BUILD_SCRIPT_HOST,agent/agent-hook) && \
		AGENT_HOOK_BUILD_ID=$$("./$$b" identity -root "$$PWD") && export AGENT_HOOK_BUILD_ID && \
		$(call BUILD_SCRIPT_HOST,agent/agent-hook,-ldflags "-X main.buildID=$$AGENT_HOOK_BUILD_ID"); }; then \
		restore; \
		echo "❌ agent-hook: build に失敗しました。build の前の binary が在れば戻し、無ければ途中の binary を取り除きました" >&2; exit 1; \
	fi; \
	trap 'exit 130' INT HUP TERM; \
	if [ -f "$$p" ]; then mv -f "$$p" "$(SCRIPT_BIN)/.agent-hook.last"; fi
	@echo "✅ agent-hook: $(SCRIPT_BIN)/agent-hook を build しました"

override AI_QUIET_EXCLUDE += sync-ai-handoff
