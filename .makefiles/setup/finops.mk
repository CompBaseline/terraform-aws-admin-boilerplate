## finops の手順書（docs/setup/finops.md）の、人が実行する確認（.makefiles/README.md の `setup/`、ADR-0031 決定26・27）。
## finops を配線するメンバーアカウントで、そのアカウントの profile で行う。scripts/aws/setup を起動するので、ホストで起動する
## （ADR-0022 決定1・3）。

setup-finops-%: export SETUP_PROFILE = $(call literal_value,PROFILE)
setup-finops-%: export SETUP_ENV = $(call literal_value,ENV)

# $(1)=入口
# host(aws/setup): aws — 実環境の資格情報で aws を起動する（ADR-0031 決定26）
define SETUP_FINOPS_RUN
@set -eu; unset_env=$$($(call TF_LOCAL,env-unset)); region=$$($(call TF_LOCAL,region "$(TF_BASE)/env/$$SETUP_ENV")); env $$unset_env AWS_PROFILE="$$SETUP_PROFILE" AWS_EC2_METADATA_DISABLED=true $(call RUN_SCRIPT_HOST_ARGS,aws/setup) $(1) -project $(TF_LOCAL_PROJECT) -region "$$region" -env "$$SETUP_ENV"
endef

.PHONY: setup-finops-preflight-check ## 配線の前: 資格情報が共有の一覧の ENV のアカウントで、anomaly monitor と subscription と予算が無い（PROFILE=<そのアカウントの read-only の profile> ENV=<メンバーの env>）
setup-finops-preflight-check:
	$(call SETUP_FINOPS_RUN,finops-preflight-check)
