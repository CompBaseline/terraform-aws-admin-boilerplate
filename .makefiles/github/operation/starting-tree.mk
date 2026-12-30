## 管理アカウントだけの開始の木を作る入口と、その検査（scripts/release/starting-tree、scripts/release/starting-tree-check）
##
## 何を外し、何を残すかは scripts/README.md の starting-tree 行と starting-tree-check 行が持つ。

# 道具の後に作り直す生成物。前の結果を読むものが在るので、-j でも1つずつ、この順に作る。
# remover:replace-begin
STARTING_TREE_REGENERATE = check-triggers-apply check-callers-apply repo-settings-apply sample-remove-paths-apply egress-apply makefiles-readme-apply agent-rules-apply
# remover:replace-with
# = STARTING_TREE_REGENERATE = check-triggers-apply check-callers-apply repo-settings-apply egress-apply makefiles-readme-apply agent-rules-apply
# remover:replace-end
STARTING_TREE_FAILED = { echo "❌ 生成物を作り直せませんでした。git restore --worktree -- . で、始める前の木（index に載せた変更を含む）に戻ります。追跡していないファイルが git status に残れば消してください" >&2; exit 1; }

.PHONY: setup-starting-tree ## 完成の木から、メンバーのアカウントの環境の root と宣言を外し、管理アカウントだけの開始の木を作って、生成物を作り直す。commit はしない。DRY_RUN=1 で計画だけを表示
setup-starting-tree:
# remover:begin
	@$(call RUN_SCRIPT,release/sample-remove,samples-removed)
# remover:end
	@$(call RUN_SCRIPT,release/starting-tree,apply$(if $(DRY_RUN), -dry-run,))
	@$(if $(DRY_RUN),,$(MAKE) -j1 --no-print-directory $(STARTING_TREE_REGENERATE) || $(STARTING_TREE_FAILED))

.PHONY: setup-member-tree ## 開始の木か途中の木に、メンバーのアカウントの環境（ENV=<env>）を1つ足す段（STAGE=1 か 2）の変更を作る。commit はしない。DRY_RUN=1 で計画だけを表示。段2 は、出した条件を確かめた後に CONFIRMED=1 で作る。完成の木が履歴に無ければ COMPLETE=<commit>、先に在る env のファイルの変更を見終えたら SEEN=<commit> で渡す
setup-member-tree: export MEMBER_TREE_ENV = $(call literal_value,ENV)
setup-member-tree: export MEMBER_TREE_STAGE = $(call literal_value,STAGE)
setup-member-tree: export MEMBER_TREE_COMPLETE = $(call literal_value,COMPLETE)
setup-member-tree: export MEMBER_TREE_SEEN = $(call literal_value,SEEN)
setup-member-tree:
	@$(call RUN_SCRIPT,release/starting-tree,"$$@") starting-tree stage -env "$$MEMBER_TREE_ENV" -stage "$$MEMBER_TREE_STAGE" -complete "$$MEMBER_TREE_COMPLETE" -seen "$$MEMBER_TREE_SEEN"$(if $(filter 1,$(CONFIRMED)), -confirmed,)$(if $(DRY_RUN), -dry-run,)
	@$(if $(filter 2,$(STAGE)),$(if $(DRY_RUN),,{ $(MAKE) --no-print-directory tf-fmt TF_ROOTS=env/admin/identity && $(MAKE) -j1 --no-print-directory $(STARTING_TREE_REGENERATE); } || $(STARTING_TREE_FAILED)))

.PHONY: starting-tree-placed ## [CI] 完成の木から、メンバーの環境（KEEP=<env,...>。空なら無し）を置き終えた途中の木を作って、生成物を作り直す。段の検査の入力に使う
starting-tree-placed: export STARTING_TREE_KEEP = $(call literal_value,KEEP)
starting-tree-placed:
	@$(call RUN_SCRIPT,release/starting-tree,"$$@") starting-tree apply -keep "$$STARTING_TREE_KEEP"
	@$(MAKE) -j1 --no-print-directory $(STARTING_TREE_REGENERATE) || $(STARTING_TREE_FAILED)

.PHONY: starting-tree-regenerate ## [CI] 開始の木と途中の木の生成物を作り直す
starting-tree-regenerate:
	@$(MAKE) -j1 --no-print-directory $(STARTING_TREE_REGENERATE) || $(STARTING_TREE_FAILED)

.PHONY: starting-tree-bring-up-values ## [CI] index に載せた開始の木に、bootstrap の段4 の間だけの値（Identity Center の無効と、実行者の名前）を入れる。index には載せない
starting-tree-bring-up-values:
	@$(call RUN_SCRIPT,release/starting-tree,bring-up-values)

.PHONY: starting-tree-check ## 完成の木から開始の木を作れ、残るべきものが残るかを検査（書き換えなし）。開始の木では、残るべきものだけを見る
starting-tree-check:
	@$(call RUN_SCRIPT,release/starting-tree-check,check)

.PHONY: starting-tree-compare ## [CI] 作り直しまで済ませて index に載せた開始の木を、完成の木の commit（BASE=<SHA>）と照らす
starting-tree-compare:
	@$(call RUN_SCRIPT,release/starting-tree-check,compare -base "$(BASE)")

.PHONY: starting-tree-stage ## [CI] 木の段（complete・partial・starting）を GITHUB_OUTPUT の行の形で出す
starting-tree-stage:
	@$(call RUN_SCRIPT,release/starting-tree-check,stage)

.PHONY: starting-tree-rows ## [CI] 起動の種類（EVENT=<pull_request|workflow_dispatch>）で走る、段の木の検査の行を GITHUB_OUTPUT の行の形で出す
starting-tree-rows: export STARTING_TREE_EVENT = $(call literal_value,EVENT)
starting-tree-rows:
	@$(call RUN_SCRIPT,release/starting-tree-check,"$$@") starting-tree-check rows -event "$$STARTING_TREE_EVENT"
