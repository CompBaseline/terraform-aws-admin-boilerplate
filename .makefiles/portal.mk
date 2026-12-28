## 公開する構成図（ADR-0704）
##
## 材料は reference の plan だけ。plan を読む段と取り出す段は Policy Test と同じ道具（scripts/terraform/tf-policy）が持ち、
## 宣言（docs/portal/diagrams.json）との照合と図の材料の組み立て、コンテナへ写して描く段は scripts/repo/arch-portal が持つ。
## 出力はどれも $(PORTAL_OUT) の下で、commit しない。

PORTAL_DECL = docs/portal/diagrams.json
# tf-policy plan の -out はリポジトリ直下の tmp/ の下に限る。
PORTAL_OUT = tmp/arch-portal

.PHONY: portal-graph ## reference の plan を構成図の宣言と照らし、図の材料を作る（描かない）
# host(terraform/provider-schema): terraform — tf-policy が起動する道具をビルドする。ホストの terraform で schema を引く
# host(terraform/tf-policy): terraform — ホストの terraform で plan を読む
portal-graph: tf-init
	@$(call BUILD_SCRIPT_HOST,terraform/provider-schema)
	@PATH="$(CURDIR)/$(SCRIPT_BIN):$$PATH" $(call RUN_SCRIPT_HOST,terraform/tf-policy,plan -base "$(TF_BASE)" -data "$(TF_GATES_DATA)" -out "$(PORTAL_OUT)/run" $(TF_POLICY_CANARY_FLAGS))
	@$(call RUN_SCRIPT,terraform/tf-policy,extract -out "$(PORTAL_OUT)/run" -decl $(POLICY_PLAN_DECL) -policy $(POLICY_PLAN_DIR))
	@$(call RUN_SCRIPT,repo/arch-portal,graph -decl $(PORTAL_DECL) -usecases usecases -inputs "$(PORTAL_OUT)/run/inputs" -out "$(PORTAL_OUT)/graphs")

.PHONY: portal-draw ## 構成図を描く（網につながないコンテナの中で TerraVision を起動する）
# host(toolchain/compose-run): docker — 描く道具のイメージを組む
# host(repo/arch-portal): docker — 図の材料をコンテナへ写し、描いた画像を取り出す
portal-draw: portal-graph
	@$(call RUN_SCRIPT_HOST,toolchain/compose-run,check-build -target portal_tools -tag portal-tools -iidfile $(PORTAL_OUT)/image.iid portal_tool_runner)
	@$(call RUN_SCRIPT_HOST,repo/arch-portal,draw -graphs "$(PORTAL_OUT)/graphs" -iidfile $(PORTAL_OUT)/image.iid -out "$(PORTAL_OUT)/images")

.PHONY: portal-site ## 構成図のページを作り、公開前の検査をして、公開する tar に入れる（PORTAL_PUBLISH=true|false が必須。公開はしない）
# host(repo/arch-portal): git — 公開する形（PORTAL_PUBLISH=true）で、HEAD と差分の有無を読む
portal-site: portal-publish-arg portal-draw
	@$(call RUN_SCRIPT_HOST,repo/arch-portal,page -graphs "$(PORTAL_OUT)/graphs" -images "$(PORTAL_OUT)/images" -usecases usecases -publish "$(PORTAL_PUBLISH)" -release "$(PORTAL_OUT)/release.json" -out "$(PORTAL_OUT)/site")
	@$(call RUN_SCRIPT_HOST,repo/arch-portal,check -decl $(PORTAL_DECL) -site "$(PORTAL_OUT)/site" -publish "$(PORTAL_PUBLISH)" -release "$(PORTAL_OUT)/release.json" -out "$(PORTAL_OUT)/artifact/artifact.tar")

# 描く前に落とす。値は recipe の中で見る —— job-tools-lint が、引数の無い形で入口を展開する。
.PHONY: portal-publish-arg
portal-publish-arg:
	@case "$${PORTAL_PUBLISH-}" in true|false) ;; *) echo "❌ PORTAL_PUBLISH は true か false です（公開する形のページは true）" >&2; exit 1 ;; esac

.PHONY: portal-released ## 起動の commit が、公開済みのリリースの1つであることを確かめる（構成図の公開の前。GitHub を読むだけ）
# host(repo/arch-portal): git,github — origin のタグを git で、Release と記録を gh で読む
portal-released:
	@$(call RUN_SCRIPT_HOST_GITHUB,repo/arch-portal,released -out "$(PORTAL_OUT)/release.json",GH_TOKEN)
