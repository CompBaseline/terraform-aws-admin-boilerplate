## 管理アカウントだけの開始の木を作る入口と、その検査（scripts/release/starting-tree、scripts/release/starting-tree-check）
##
## 何を外し、何を残すかは scripts/README.md の starting-tree 行と starting-tree-check 行が持つ。

# 道具の後に作り直す生成物。前の結果を読むものが在るので、-j でも1つずつ、この順に作る。
# remover:replace-begin
STARTING_TREE_REGENERATE = check-triggers-apply check-callers-apply repo-settings-apply sample-remove-paths-apply egress-apply makefiles-readme-apply agent-rules-apply
# remover:replace-with
# = STARTING_TREE_REGENERATE = check-triggers-apply check-callers-apply repo-settings-apply egress-apply makefiles-readme-apply agent-rules-apply
# remover:replace-end
# 完成の木から写した root の lock と workflow の pin は、記録の後に進んだ宣言から作り直す。
MEMBER_ROOTS_REGENERATE = tf-lock-apply pin-actions-apply pin-runners-apply
STARTING_TREE_FAILED = { echo "❌ 生成物を作り直せませんでした。git restore --worktree -- . で、始める前の木（index に載せた変更を含む）に戻ります。追跡していないファイルが git status に残れば消してください" >&2; exit 1; }

.PHONY: setup-starting-tree ## 完成の木から、メンバーのアカウントの環境の root と宣言を外し、管理アカウントだけの開始の木を作って、生成物を作り直す。commit はしない。DRY_RUN=1 で計画だけを表示
setup-starting-tree:
# remover:begin
	@$(call RUN_SCRIPT,release/sample-remove,samples-removed)
# remover:end
	@$(call RUN_SCRIPT,release/starting-tree,apply$(if $(DRY_RUN), -dry-run,))
	@$(if $(DRY_RUN),,$(MAKE) -j1 --no-print-directory $(STARTING_TREE_REGENERATE) || $(STARTING_TREE_FAILED))

.PHONY: setup-member-tree ## 開始の木か途中の木に、メンバーのアカウントの環境（ENV=<env>）を1つ足し、立ち上げを閉じて片付けるまでの段（STAGE=1 から 5）の変更を作る。commit はしない。DRY_RUN=1 で計画だけを表示。log-archive の段1 のほかは、出した条件を確かめた後に CONFIRMED=1 で作る。prd の段4 は、予告を通らない文の宣言に書く issue の番号を ISSUE=<番号> で渡す。完成の木が履歴に無ければ COMPLETE=<commit>、先に在る env のファイルの変更を見終えたら SEEN=<commit> で渡す
setup-member-tree: export MEMBER_TREE_ENV = $(call literal_value,ENV)
setup-member-tree: export MEMBER_TREE_STAGE = $(call literal_value,STAGE)
setup-member-tree: export MEMBER_TREE_COMPLETE = $(call literal_value,COMPLETE)
setup-member-tree: export MEMBER_TREE_SEEN = $(call literal_value,SEEN)
setup-member-tree: export MEMBER_TREE_ISSUE = $(call literal_value,ISSUE)
setup-member-tree:
	@$(call RUN_SCRIPT,release/starting-tree,"$$@") starting-tree stage -env "$$MEMBER_TREE_ENV" -stage "$$MEMBER_TREE_STAGE" -complete "$$MEMBER_TREE_COMPLETE" -seen "$$MEMBER_TREE_SEEN" -issue "$$MEMBER_TREE_ISSUE"$(if $(filter 1,$(CONFIRMED)), -confirmed,)$(if $(DRY_RUN), -dry-run,)
	@$(if $(filter 2 4,$(STAGE)),$(if $(DRY_RUN),,{ $(MAKE) --no-print-directory tf-fmt TF_ROOTS=env/admin/identity && $(MAKE) -j1 --no-print-directory $(STARTING_TREE_REGENERATE); } || $(STARTING_TREE_FAILED)))
	@$(if $(filter 5,$(STAGE)),$(if $(DRY_RUN),,{ $(MAKE) --no-print-directory tf-fmt TF_ROOTS=env && $(MAKE) -j1 --no-print-directory $(STARTING_TREE_REGENERATE); } || $(STARTING_TREE_FAILED)))
	@$(if $(filter 3,$(STAGE)),$(if $(DRY_RUN),,{ $(MAKE) --no-print-directory tf-fmt TF_ROOTS=env && $(MAKE) -j1 --no-print-directory $(MEMBER_ROOTS_REGENERATE) $(STARTING_TREE_REGENERATE); } || $(STARTING_TREE_FAILED)))

.PHONY: setup-audit-tree ## env の段と段の間と、すべての env の後に要る、監査の配線を足す変更を作る。STEP=config は、log-archive を閉じた後に、GuardDuty の受けと管理アカウントの Config を足す。DETECTORS_FILE=<ファイル> に、setup-security-tooling-detectors の出したリージョンと ID の行だけを写して渡す（リポジトリの tmp/ の下に置く）。STEP=reader は、security を閉じた後に、証跡の読み手を足す。STEP=ledger は、すべての env を閉じた後に、運用の台帳を log-archive に置く。STEP=ledger-key は、その apply の後に、各 env に台帳の鍵を引かせ、完成の木の記録を消して立ち上げを終える。commit はしない。出した条件を確かめた後に CONFIRMED=1 で作る。DRY_RUN=1 で計画だけを表示。完成の木が履歴に無ければ COMPLETE=<commit> で渡す
setup-audit-tree: export AUDIT_TREE_STEP = $(call literal_value,STEP)
setup-audit-tree: export AUDIT_TREE_COMPLETE = $(call literal_value,COMPLETE)
setup-audit-tree: export AUDIT_TREE_DETECTORS = $(call literal_value,DETECTORS_FILE)
setup-audit-tree:
	@$(call RUN_SCRIPT,release/starting-tree,"$$@") starting-tree audit -step "$$AUDIT_TREE_STEP" -complete "$$AUDIT_TREE_COMPLETE" -detectors "$$AUDIT_TREE_DETECTORS"$(if $(filter 1,$(CONFIRMED)), -confirmed,)$(if $(DRY_RUN), -dry-run,)
	@$(if $(DRY_RUN),,{ $(MAKE) --no-print-directory tf-fmt TF_ROOTS=env && $(MAKE) -j1 --no-print-directory $(STARTING_TREE_REGENERATE); } || $(STARTING_TREE_FAILED))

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

.PHONY: starting-tree-check ## 完成の木から開始の木を作れ、残るべきものが残るかを検査（書き換えなし）。開始の木では残るべきものだけを、途中の木では環境ごとの段の組が揃っているかだけを見る。監査の配線の段はどの木でも見て、前の木の commit（BASE=<SHA>）を渡せば、そこからの移りも見る
starting-tree-check: export STARTING_TREE_BASE = $(call literal_value,BASE)
starting-tree-check:
	@$(call RUN_SCRIPT,release/starting-tree-check,"$$@") starting-tree-check check -base "$$STARTING_TREE_BASE"

.PHONY: starting-tree-compare ## [CI] 作り直しまで済ませて index に載せた開始の木を、完成の木の commit（BASE=<SHA>）と照らす
starting-tree-compare:
	@$(call RUN_SCRIPT,release/starting-tree-check,compare -base "$(BASE)")

.PHONY: starting-tree-compare-placed ## [CI] 作り直しまで済ませて index に載せた、メンバーの環境（ENV=<env>）の段3 の木を、完成の木の commit（BASE=<SHA>）と、段3 の直前の木の commit（BEFORE=<SHA>）に照らす
starting-tree-compare-placed: export STARTING_TREE_ENV = $(call literal_value,ENV)
starting-tree-compare-placed: export STARTING_TREE_BASE = $(call literal_value,BASE)
starting-tree-compare-placed: export STARTING_TREE_BEFORE = $(call literal_value,BEFORE)
starting-tree-compare-placed:
	@$(call RUN_SCRIPT,release/starting-tree-check,"$$@") starting-tree-check placed -env "$$STARTING_TREE_ENV" -base "$$STARTING_TREE_BASE" -before "$$STARTING_TREE_BEFORE"

.PHONY: starting-tree-stage ## [CI] 木の段（complete・partial・starting・recovering）を GITHUB_OUTPUT の行の形で出す
starting-tree-stage:
	@$(call RUN_SCRIPT,release/starting-tree-check,stage)

.PHONY: starting-tree-rows ## [CI] 起動の種類（EVENT=<pull_request|workflow_dispatch>）で走る、段の木の検査の行を GITHUB_OUTPUT の行の形で出す
starting-tree-rows: export STARTING_TREE_EVENT = $(call literal_value,EVENT)
starting-tree-rows:
	@$(call RUN_SCRIPT,release/starting-tree-check,"$$@") starting-tree-check rows -event "$$STARTING_TREE_EVENT"

.PHONY: starting-tree-chain ## [CI] HEAD の完成の木の写しの上で、開始の木から完成の木に戻るまでの変更を、手順書の順に続けて作り、1つずつ照らす。作業中の木は変えない。段ごとの行の木の hash（ROWS=<JSON>）を渡せば、同じ時点の木と照らす
starting-tree-chain: export STARTING_TREE_ROWS = $(call literal_value,ROWS)
# host(release/starting-tree-check): make — 一時の clone の中で子の make を起動し、子がホストの terraform で整形する
starting-tree-chain:
	@$(call RUN_SCRIPT_HOST_ARGS,release/starting-tree-check) chain -rows "$$STARTING_TREE_ROWS"
